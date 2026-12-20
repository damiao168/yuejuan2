package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/observability"
	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/server"
)

func TestGatewayMetricsListenerWorksWithAndWithoutInternalTLS(t *testing.T) {
	certificateServer := httptest.NewTLSServer(http.NotFoundHandler())
	certificate := certificateServer.TLS.Certificates[0]
	certificateServer.Close()
	for _, withTLS := range []bool{false, true} {
		name := "HTTP and metrics"
		if withTLS {
			name = "HTTP TLS and metrics"
		}
		t.Run(name, func(t *testing.T) {
			cfg := config.Config{Service: config.ServiceConfig{Host: "127.0.0.1", MetricsHost: "127.0.0.1", MetricsPort: 9091}}
			if withTLS {
				cfg.Service.InternalTLSPort = 8443
			}
			apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/health/live" {
					http.NotFound(w, r)
					return
				}
				_, _ = io.WriteString(w, "api ready")
			})
			listeners := newGatewayListeners(cfg, apiHandler, server.NewMetricsHandler(observability.NewRegistry()))
			for index := range listeners {
				// 测试使用独立临时端口；TLS 仍执行真实握手，不依赖本机部署证书。
				listeners[index].server.Addr = "127.0.0.1:0"
				if listeners[index].tls {
					listeners[index].server.TLSConfig.Certificates = []tls.Certificate{certificate}
				}
			}
			if err := bindGatewayListeners(t.Context(), listeners); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				done <- serveGatewayListeners(ctx, listeners, time.Second, logger.New(io.Discard, "error"), nil)
			}()
			t.Cleanup(cancel)
			for _, current := range listeners {
				client := &http.Client{Timeout: 2 * time.Second}
				scheme, path := "http", "/health/live"
				if current.tls {
					scheme = "https"
					client = certificateServer.Client()
					client.Timeout = 2 * time.Second
				}
				if current.name == "metrics" {
					path = "/metrics"
				}
				response, err := client.Get(scheme + "://" + current.listener.Addr().String() + path)
				if err != nil {
					t.Fatal(err)
				}
				body, _ := io.ReadAll(response.Body)
				response.Body.Close()
				client.CloseIdleConnections()
				if response.StatusCode != http.StatusOK || (current.name == "metrics" && !strings.Contains(string(body), "# TYPE")) {
					t.Fatalf("listener %s used wrong handler or protocol: %d %s", current.name, response.StatusCode, body)
				}
			}
			cancel()
			awaitGatewayStop(t, done, false)
			assertGatewayListenersClosed(t, listeners)
		})
	}
}

func TestGatewayMetricsDefaultDoesNotOpenAnAdditionalListener(t *testing.T) {
	cfg := config.Config{Service: config.ServiceConfig{Host: "127.0.0.1"}}
	listeners := newGatewayListeners(cfg, http.NotFoundHandler(), http.NotFoundHandler())
	if len(listeners) != 1 || listeners[0].name != "api" {
		t.Fatalf("default must not add a metrics listener: %#v", listeners)
	}
}

func TestGatewayBindFailureReleasesEarlierListeners(t *testing.T) {
	var listenConfig net.ListenConfig
	occupied, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	listeners := []gatewayListener{
		{name: "api", server: &http.Server{Addr: "127.0.0.1:0"}},
		{name: "metrics", server: &http.Server{Addr: occupied.Addr().String()}},
	}
	if err := bindGatewayListeners(t.Context(), listeners); err == nil || !strings.Contains(err.Error(), "metrics") {
		t.Fatalf("occupied metrics listener must fail startup: %v", err)
	}
	assertGatewayListenersClosed(t, listeners[:1])
}

func TestCanceledStartupDoesNotBindGatewayListeners(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	listeners := []gatewayListener{{name: "api", server: &http.Server{Addr: "127.0.0.1:0"}}}
	if err := bindGatewayListeners(ctx, listeners); !errors.Is(err, context.Canceled) || listeners[0].listener != nil {
		t.Fatalf("canceled startup must leave its listener unbound: %v", err)
	}
}

func TestGatewayTLSFailureClosesEveryListener(t *testing.T) {
	listeners := []gatewayListener{
		{name: "api", server: &http.Server{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler()}},
		{name: "internal_tls", server: &http.Server{Addr: "127.0.0.1:0"}, tls: true, certFile: "missing-test-only.crt", keyFile: "missing-test-only.key"},
		{name: "metrics", server: &http.Server{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler()}},
	}
	if err := bindGatewayListeners(t.Context(), listeners); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- serveGatewayListeners(context.Background(), listeners, time.Second, logger.New(io.Discard, "error"), nil)
	}()
	awaitGatewayStop(t, done, true)
	assertGatewayListenersClosed(t, listeners)
}

type panicAcceptListener struct {
	net.Listener
	fail <-chan struct{}
}

func (l panicAcceptListener) Accept() (net.Conn, error) {
	<-l.fail
	panic("synthetic private listener failure")
}

func TestGatewayListenerPanicClosesOtherListeners(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	listeners := []gatewayListener{
		{name: "api", server: &http.Server{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler()}},
		{name: "metrics", server: &http.Server{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler()}},
	}
	if err := bindGatewayListeners(ctx, listeners); err != nil {
		t.Fatal(err)
	}
	addresses := []string{listeners[0].listener.Addr().String(), listeners[1].listener.Addr().String()}
	fail := make(chan struct{})
	listeners[1].listener = panicAcceptListener{Listener: listeners[1].listener, fail: fail}
	reported := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- serveGatewayListeners(ctx, listeners, time.Second, logger.New(io.Discard, "error"), func(_ context.Context, name, stack string) {
			if stack == "" || strings.Contains(stack, "synthetic private listener failure") {
				t.Error("listener panic log did not preserve the redaction boundary")
			}
			reported <- name
		})
	}()
	// 先确认另一监听真正接收请求，再让指标监听异常，测试协调停机而不是只测试绑定失败。
	client := &http.Client{Timeout: time.Second}
	response, err := client.Get("http://" + addresses[0] + "/health/live")
	close(fail)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	client.CloseIdleConnections()
	select {
	case err := <-done:
		if !errors.Is(err, safego.ErrPanic) || !strings.Contains(err.Error(), "serve metrics") {
			t.Fatalf("unexpected gateway shutdown cause: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gateway listeners did not drain after a panic")
	}
	if name := <-reported; name != "gateway_metrics_serve" {
		t.Fatalf("reported listener = %s", name)
	}
	for _, address := range addresses {
		if conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond); err == nil {
			conn.Close()
			t.Fatalf("address %s still accepts connections after coordinated shutdown", address)
		}
	}
}

func TestGatewayShutdownDeadlineClosesAllActiveListeners(t *testing.T) {
	started := make(chan struct{}, 2)
	handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
	})
	listeners := []gatewayListener{
		{name: "api", server: &http.Server{Addr: "127.0.0.1:0", Handler: handler}},
		{name: "metrics", server: &http.Server{Addr: "127.0.0.1:0", Handler: handler}},
	}
	if err := bindGatewayListeners(t.Context(), listeners); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- serveGatewayListeners(ctx, listeners, 20*time.Millisecond, logger.New(io.Discard, "error"), nil)
	}()
	requestsDone := make(chan struct{}, 2)
	for _, current := range listeners {
		go func() {
			client := &http.Client{Timeout: 2 * time.Second}
			if response, err := client.Get("http://" + current.listener.Addr().String() + "/slow"); err == nil {
				response.Body.Close()
			}
			client.CloseIdleConnections()
			requestsDone <- struct{}{}
		}()
	}
	for range listeners {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("request did not reach its listener")
		}
	}
	// 两个监听都有活动请求，验证共用超时后仍会逐个强制关闭，且错误收集不会阻塞停机。
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected bounded shutdown failure: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not complete")
	}
	assertGatewayListenersClosed(t, listeners)
	for range listeners {
		select {
		case <-requestsDone:
		case <-time.After(3 * time.Second):
			t.Fatal("shutdown did not release request connection")
		}
	}
}

func awaitGatewayStop(t *testing.T, done <-chan error, wantError bool) {
	t.Helper()
	select {
	case err := <-done:
		if (err != nil) != wantError {
			t.Fatalf("gateway stop error=%v, want error=%v", err, wantError)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gateway listeners did not stop")
	}
}

func assertGatewayListenersClosed(t *testing.T, listeners []gatewayListener) {
	t.Helper()
	for _, current := range listeners {
		if tcp, ok := current.listener.(*net.TCPListener); ok {
			_ = tcp.SetDeadline(time.Now().Add(100 * time.Millisecond))
		}
		if _, err := current.listener.Accept(); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("listener %s remained open: %v", current.name, err)
		}
	}
}
