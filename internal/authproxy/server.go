package authproxy

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"
)

// localServer 在启动前预留仅回环可访问的临时端口，保证上游绑定到同一监听器。
type localServer struct {
	listener net.Listener
	server   *http.Server
	done     chan error
}

func listenLocal(handler http.Handler) (*localServer, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	return &localServer{
		listener: ln,
		server:   &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second},
		done:     make(chan error, 1),
	}, nil
}

func (s *localServer) ListenPort() int      { return s.listener.Addr().(*net.TCPAddr).Port }
func (s *localServer) Errors() <-chan error { return s.done }

func (s *localServer) Start() error {
	go func() {
		err := s.server.Serve(s.listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		s.done <- err
	}()
	return nil
}

func (s *localServer) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	defer s.listener.Close() // Stop 也可用于尚未 Start 的监听器
	return s.server.Shutdown(ctx)
}
