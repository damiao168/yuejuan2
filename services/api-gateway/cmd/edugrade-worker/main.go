package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/server"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) > 0 && args[0] == "--check-schema-version" {
		if len(args) != 2 {
			log.Print("usage: edugrade-worker --check-schema-version VERSION")
			return 2
		}
		// 离线检查使用正常启动的版本门禁，不需要环境文件或数据库连接。
		if err := db.CheckSchemaVersion(args[1]); err != nil {
			log.Print(err)
			return 1
		}
		return 0
	}
	// 新探针区分需手动切换的过渡镜像，升级脚本可在停机前拒绝旧版。
	if len(args) == 1 && (args[0] == "--check-subjective-worker-cutover" || args[0] == "--check-native-subjective-queue") {
		return 0
	}
	concurrency, err := parseWorkerConcurrency(args, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		log.Printf("parse edugrade-worker flags: %v", err)
		return 2
	}
	cfg, err := config.LoadWorker(".env")
	if err != nil {
		log.Printf("load worker config: %v", err)
		return 1
	}
	cfg.Service.Name = "edugrade-worker"
	logg := logger.New(os.Stdout, cfg.Service.LogLevel)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := runWorker(ctx, cfg, logg, concurrency); err != nil {
		logg.Error(ctx, "edugrade worker stopped unexpectedly", map[string]any{"error": err.Error()})
		return 1
	}
	return 0
}

func parseWorkerConcurrency(args []string, output io.Writer) (int, error) {
	flags := flag.NewFlagSet("edugrade-worker", flag.ContinueOnError)
	flags.SetOutput(output)
	concurrency := flags.Int("concurrency", 1, "number of concurrent paper-parse tasks per process")
	if err := flags.Parse(args); err != nil {
		return 0, err
	}
	if flags.NArg() != 0 {
		return 0, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if *concurrency < 1 || *concurrency > paper.MaxParseWorkerConcurrency {
		return 0, fmt.Errorf("concurrency must be between 1 and %d", paper.MaxParseWorkerConcurrency)
	}
	return *concurrency, nil
}

func runWorker(ctx context.Context, cfg config.Config, logg *logger.Logger, concurrency int) (err error) {
	var listener net.Listener
	if cfg.Service.MetricsPort > 0 {
		var listenConfig net.ListenConfig
		listener, err = listenConfig.Listen(ctx, "tcp", cfg.Service.MetricsAddr())
		if err != nil {
			return fmt.Errorf("bind worker metrics listener: %w", err)
		}
		defer listener.Close()
	}
	worker, err := server.NewBackgroundWorker(ctx, cfg, logg, concurrency)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	defer func() { err = errors.Join(err, worker.Close()) }()
	logg.Info(ctx, "edugrade worker started", nil)
	var listenerFailure <-chan error
	if listener != nil {
		mux := http.NewServeMux()
		mux.Handle("/metrics", worker.MetricsHandler())
		mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})
		// 专用监听仅供内部存活检查和抓取指标，不提供业务处理器。
		metrics := &http.Server{
			Handler: mux, ReadHeaderTimeout: 3 * time.Second,
			ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second,
		}
		listenerFailure = safego.Go(ctx, worker.ReportBackgroundPanic, "worker_metrics_serve", func(context.Context) error {
			return metrics.Serve(listener)
		})
		defer func() {
			_ = metrics.Close()
			<-listenerFailure
		}()
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-worker.Failure():
		return err
	case err := <-listenerFailure:
		return fmt.Errorf("serve worker metrics listener: %w", err)
	}
}
