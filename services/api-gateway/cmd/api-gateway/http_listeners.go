package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/server"
)

type gatewayListener struct {
	name     string
	server   *http.Server
	listener net.Listener
	tls      bool
	certFile string
	keyFile  string
}

type gatewayHTTPListener struct {
	net.Listener
	ctx    context.Context
	report safego.Reporter
	label  string
}

func (l gatewayHTTPListener) Close() error {
	// net/http 在内部持锁关闭监听。让底层异常以 error 返回，避免 Server 的停机状态卡在锁内。
	return safego.Run(l.ctx, l.report, l.label, l.Listener.Close)
}

func runGateway(cfg config.Config, logg *logger.Logger) error {
	srv, cleanup, err := server.New(cfg, logg)
	if err != nil {
		return err
	}
	defer cleanup()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if failure := srv.WorkerFailure(); failure != nil {
		// 回退模式下任一循环意外退出也要关停监听，避免网关继续接受无人处理的任务。
		monitored, cancel := context.WithCancelCause(ctx)
		watcher := safego.Go(monitored, srv.ReportBackgroundPanic, "gateway_worker_watch", func(ctx context.Context) error {
			select {
			case err := <-failure:
				cancel(err)
			case <-ctx.Done():
			}
			return nil
		})
		defer func() {
			cancel(nil)
			<-watcher
		}()
		ctx = monitored
	}
	listeners := newGatewayListeners(cfg, srv.Handler(), srv.MetricsHandler())
	if err := bindGatewayListeners(ctx, listeners); err != nil {
		if errors.Is(err, context.Canceled) {
			return workerFailureCause(ctx)
		}
		return err
	}
	return errors.Join(serveGatewayListeners(ctx, listeners, cfg.Service.ShutdownTimeout, logg, srv.ReportBackgroundPanic), workerFailureCause(ctx))
}

func workerFailureCause(ctx context.Context) error {
	err := context.Cause(ctx)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func newGatewayListeners(cfg config.Config, apiHandler, metricsHandler http.Handler) []gatewayListener {
	newServer := func(addr string, handler http.Handler) *http.Server {
		return &http.Server{
			Addr: addr, Handler: handler,
			ReadHeaderTimeout: cfg.Service.ReadHeaderTimeout,
			ReadTimeout:       cfg.Service.ReadTimeout,
			WriteTimeout:      cfg.Service.WriteTimeout,
			IdleTimeout:       cfg.Service.IdleTimeout,
			MaxHeaderBytes:    cfg.Security.MaxHeaderBytes,
		}
	}
	listeners := []gatewayListener{{name: "api", server: newServer(cfg.Service.Addr(), apiHandler)}}
	if cfg.Service.InternalTLSPort > 0 {
		internalServer := newServer(cfg.Service.InternalTLSAddr(), apiHandler)
		internalServer.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		listeners = append(listeners, gatewayListener{name: "internal_tls", server: internalServer, tls: true, certFile: cfg.Service.InternalTLSCertFile, keyFile: cfg.Service.InternalTLSKeyFile})
	}
	if cfg.Service.MetricsPort > 0 {
		listeners = append(listeners, gatewayListener{name: "metrics", server: newServer(cfg.Service.MetricsAddr(), metricsHandler)})
	}
	return listeners
}

// 全部绑定成功后才开始处理请求；指标端口冲突或其他绑定失败时释放此前端口，避免半启动。
func bindGatewayListeners(ctx context.Context, listeners []gatewayListener) error {
	var listenConfig net.ListenConfig
	for index := range listeners {
		var listener net.Listener
		err := ctx.Err()
		// ListenConfig 的上下文用于地址解析，数字地址仍须在绑定前单独检查退出信号。
		if err == nil {
			listener, err = listenConfig.Listen(ctx, "tcp", listeners[index].server.Addr)
		}
		if err != nil {
			for _, bound := range listeners[:index] {
				_ = bound.listener.Close()
			}
			return fmt.Errorf("bind %s listener: %w", listeners[index].name, err)
		}
		listeners[index].listener = listener
	}
	return nil
}

func serveGatewayListeners(ctx context.Context, listeners []gatewayListener, shutdownTimeout time.Duration, logg *logger.Logger, report safego.Reporter) error {
	// 任一监听先退出都通知协调器关停。通道给每个监听留一格，关停期间也可交回结果。
	errCh := make(chan error, len(listeners))
	serving := make([]<-chan error, len(listeners))
	for index, current := range listeners {
		serving[index] = safego.Go(ctx, report, "gateway_"+current.name+"_serve", func(ctx context.Context) error {
			logg.Info(ctx, "gateway listener starting", map[string]any{"listener": current.name, "addr": current.listener.Addr().String()})
			listener := gatewayHTTPListener{Listener: current.listener, ctx: ctx, report: report, label: "gateway_" + current.name + "_shutdown"}
			if current.tls {
				return current.server.ServeTLS(listener, current.certFile, current.keyFile)
			}
			return current.server.Serve(listener)
		}, func(err error) {
			if err != nil {
				err = fmt.Errorf("serve %s listener: %w", current.name, err)
			}
			errCh <- err
		})
	}
	var stoppedErr error
	select {
	case <-ctx.Done():
		logg.Info(context.Background(), "gateway shutdown requested", nil)
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			stoppedErr = err
		}
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	// 同时停止所有监听，不能让业务慢请求拖延指标或 TLS 端口的关闭；超时后强制释放连接。
	shuttingDown := make([]<-chan error, len(listeners))
	for index, current := range listeners {
		label := "gateway_" + current.name + "_shutdown"
		shuttingDown[index] = safego.Go(shutdownCtx, report, label, func(shutdownCtx context.Context) error {
			err := safego.Run(shutdownCtx, report, label, func() error { return current.server.Shutdown(shutdownCtx) })
			if err != nil {
				err = errors.Join(err, safego.Run(shutdownCtx, report, label, func() error {
					_ = current.server.Close()
					return nil
				}))
			}
			// ServeTLS 在装载证书前失败时尚未由 Server 接管底层监听。
			closeErr := safego.Run(shutdownCtx, report, label, func() error {
				_ = current.listener.Close()
				return nil
			})
			return errors.Join(err, closeErr)
		})
	}
	for index, done := range shuttingDown {
		if err := <-done; err != nil {
			stoppedErr = errors.Join(stoppedErr, fmt.Errorf("shutdown %s listener: %w", listeners[index].name, err))
		}
	}
	for _, done := range serving {
		<-done
	}
	close(errCh)
	for err := range errCh {
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			stoppedErr = errors.Join(stoppedErr, err)
		}
	}
	logg.Info(context.Background(), "api gateway stopped", nil)
	return stoppedErr
}
