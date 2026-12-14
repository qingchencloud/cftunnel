package authproxy

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/qingchencloud/cftunnel/internal/config"
)

//go:embed login.html
var loginHTML []byte

const cookieName = "__cftunnel_auth"
const loginPath = "/___auth/login"

// RFC 6750 §2.1: b64token. 不接受查询参数或表单中的 Bearer。
var bearerSyntax = regexp.MustCompile(`^[-A-Za-z0-9._~+/]+=*$`)

func HashBearerToken(token string) (string, error) {
	if len(token) > 8192 || !bearerSyntax.MatchString(token) {
		return "", fmt.Errorf("Bearer 令牌必须是非空的单行 RFC 6750 token，最多 8192 字节")
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:]), nil
}

// RandomKey 生成 32 字节随机签名密钥
func RandomKey() []byte {
	key := make([]byte, 32)
	rand.Read(key)
	return key
}

// Config 鉴权代理配置。表单登录和 Bearer 必须二选一。
type Config struct {
	Username     string
	Password     string
	TargetPort   string
	SigningKey   []byte
	CookieTTL    time.Duration
	BearerSHA256 []byte
}

// ForPort 将持久化的凭证转成代理配置，quick 和命名路由共用。
func ForPort(port string, auth config.AuthProxy) (Config, error) {
	key, err := hex.DecodeString(auth.SigningKey)
	if err != nil {
		return Config{}, fmt.Errorf("signing_key 无效")
	}
	digest, err := hex.DecodeString(auth.BearerSHA256)
	if err != nil {
		return Config{}, fmt.Errorf("bearer_sha256 无效")
	}
	if auth.CookieTTL < 0 || int64(auth.CookieTTL) > (1<<63-1)/int64(time.Second) {
		return Config{}, fmt.Errorf("cookie_ttl 超出范围")
	}
	c := Config{
		Username: auth.Username, Password: auth.Password, SigningKey: key,
		CookieTTL:    time.Duration(auth.CookieTTL) * time.Second,
		BearerSHA256: digest, TargetPort: port,
	}
	return c, c.validate()
}

func (c Config) validate() error {
	if port, err := strconv.ParseUint(c.TargetPort, 10, 16); err != nil || port == 0 {
		return fmt.Errorf("本地端口应为 1-65535")
	}
	if len(c.BearerSHA256) != 0 {
		if len(c.BearerSHA256) != sha256.Size || c.Username != "" || c.Password != "" || len(c.SigningKey) > 0 || c.CookieTTL != 0 {
			return fmt.Errorf("bearer_sha256 应为 64 位十六进制摘要，且不可与密码鉴权配置混用")
		}
		return nil
	}
	if c.Username == "" || c.Password == "" || len(c.SigningKey) < 32 {
		return fmt.Errorf("密码鉴权需要非空的用户名、密码和至少 32 字节的 signing_key")
	}
	if c.CookieTTL != 0 && c.CookieTTL < time.Second {
		return fmt.Errorf("cookie_ttl 应至少为 1 秒")
	}
	return nil
}

// Proxy 可作为 quick 的独立代理，也可作为命名路由网关中的 HTTP 处理器。
type Proxy struct {
	*localServer
	cfg     Config
	reverse *httputil.ReverseProxy
}

func newHandler(cfg Config) *Proxy {
	if cfg.CookieTTL == 0 {
		cfg.CookieTTL = 24 * time.Hour
	}
	target := &url.URL{Scheme: "http", Host: "127.0.0.1:" + cfg.TargetPort}
	rp := httputil.NewSingleHostReverseProxy(target)
	// 源站的 public 缓存策略不能覆盖隧道的访问控制。
	rp.ModifyResponse = func(resp *http.Response) error {
		resp.Header.Set("Cache-Control", "no-store")
		return nil
	}
	return &Proxy{cfg: cfg, reverse: rp}
}

func New(cfg Config) (*Proxy, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	p := newHandler(cfg)
	srv, err := listenLocal(p)
	if err != nil {
		return nil, err
	}
	p.localServer = srv
	if port, _ := strconv.Atoi(cfg.TargetPort); port == p.ListenPort() {
		p.Stop()
		return nil, fmt.Errorf("代理端口与本地服务冲突，请重试")
	}
	return p, nil
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 先鉴权，再由 ReverseProxy 处理 HTTP 和 WebSocket Upgrade。
	if len(p.cfg.BearerSHA256) != 0 {
		if !p.checkBearer(r) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("WWW-Authenticate", `Bearer realm="cftunnel"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
	} else if r.Method == http.MethodPost && r.URL.Path == loginPath {
		w.Header().Set("Cache-Control", "no-store")
		p.handleLogin(w, r)
		return
	} else if !p.checkAuth(r) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Upgrade") != "" || r.Method != http.MethodGet {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(loginHTML)
		return
	}

	// 不把本代理消费的凭证交给后端；密码模式下允许应用自有的 Authorization。
	out := r.Clone(r.Context())
	if len(p.cfg.BearerSHA256) != 0 {
		out.Header.Del("Authorization")
	}
	if _, err := r.Cookie(cookieName); err == nil {
		out.Header.Del("Cookie")
		for _, c := range r.Cookies() {
			if c.Name != cookieName {
				out.AddCookie(c)
			}
		}
	}
	p.reverse.ServeHTTP(w, out)
}

func (p *Proxy) checkBearer(r *http.Request) bool {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return false
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	token = strings.TrimLeft(token, " ")
	if len(token) > 8192 || !bearerSyntax.MatchString(token) {
		return false
	}
	sum := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(sum[:], p.cfg.BearerSHA256) == 1
}

func (p *Proxy) handleLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid login form", http.StatusBadRequest)
		return
	}
	// 只读取 POST 表单，不从 URL 获取凭证。
	userOK := subtle.ConstantTimeCompare([]byte(r.PostForm.Get("username")), []byte(p.cfg.Username))
	passOK := subtle.ConstantTimeCompare([]byte(r.PostForm.Get("password")), []byte(p.cfg.Password))
	if userOK&passOK != 1 {
		http.Redirect(w, r, "/?error=1", http.StatusSeeOther)
		return
	}

	expiry := strconv.FormatInt(time.Now().Add(p.cfg.CookieTTL).Unix(), 16)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    expiry + "." + hex.EncodeToString(p.signCookie(r.Host, expiry)),
		Path:     "/",
		MaxAge:   int(p.cfg.CookieTTL.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (p *Proxy) checkAuth(r *http.Request) bool {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	expiry, signature, ok := strings.Cut(cookie.Value, ".")
	if !ok || len(signature) != sha256.Size*2 {
		return false
	}
	t, err := strconv.ParseInt(expiry, 16, 64)
	if err != nil || time.Now().Unix() >= t {
		return false
	}
	sig, err := hex.DecodeString(signature)
	return err == nil && hmac.Equal(sig, p.signCookie(r.Host, expiry))
}

// Cookie 不携带明文用户名，且换域名、用户名或密码后旧会话自动失效。
func (p *Proxy) signCookie(host, expiry string) []byte {
	mac := hmac.New(sha256.New, p.cfg.SigningKey)
	fmt.Fprintf(mac, "%q:%q:%q:%s", normalizeHost(host), p.cfg.Username, p.cfg.Password, expiry)
	return mac.Sum(nil)
}
