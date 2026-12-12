package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
	_ "time/tzdata" // exchange time zones on hosts without them

	"github.com/spf13/cobra"

	alertcontroller "alertengine/app/alert/controller"
	alertrepository "alertengine/app/alert/repository"
	assistantcontroller "alertengine/app/assistant/controller"
	"alertengine/app/assistant/openai"
	assistantservice "alertengine/app/assistant/service"
	dailycontroller "alertengine/app/daily/controller"
	dailyservice "alertengine/app/daily/service"
	enginecontroller "alertengine/app/engine/controller"
	enginerepository "alertengine/app/engine/repository"
	engineservice "alertengine/app/engine/service"
	engineworker "alertengine/app/engine/worker"
	marketservice "alertengine/app/market/service"
	"alertengine/app/market/twelvedata"
	marketworker "alertengine/app/market/worker"
	newsservice "alertengine/app/news/service"
	"alertengine/app/platform/config"
	"alertengine/app/platform/database"
	"alertengine/app/platform/httpx"
	"alertengine/app/rule"
	rulecontroller "alertengine/app/rule/controller"
	rulerepository "alertengine/app/rule/repository"
	ruleservice "alertengine/app/rule/service"
	"alertengine/app/schedule"
	"alertengine/app/web"
)

func serveCommand() *cobra.Command {
	var envFile string
	command := &cobra.Command{
		Use:   "serve",
		Short: "Run the API, the feed and the workers",
		RunE: func(c *cobra.Command, _ []string) error {
			settings, err := config.Load(envFile)
			if err != nil {
				return err
			}
			return serve(c.Context(), settings)
		},
	}
	command.Flags().StringVar(&envFile, "env-file", ".env", "file with KEY=value settings")
	return command
}

func serve(ctx context.Context, settings config.Config) error {
	db, err := database.Open(ctx, settings.DBPath)
	if err != nil {
		return err
	}
	defer func() {
		if err := db.Close(); err != nil {
			slog.Error("close database", "error", err)
		}
	}()

	reader, err := database.OpenReader(settings.DBPath)
	if err != nil {
		return err
	}
	defer func() {
		if err := reader.Close(); err != nil {
			slog.Error("close database reader", "error", err)
		}
	}()
	alerts := alertrepository.New(reader)

	state := enginerepository.New(db)
	engine := engineservice.New(state)
	rules := ruleservice.New(rulerepository.New(db), engine)
	market := marketservice.New(twelvedata.New(settings.APIKey, settings.CreditsPerMinute))
	daily := dailyservice.New(market, state)
	dailyRules := schedule.New("daily", time.Minute, rules.Daily, daily.Evaluate)
	newsRules := schedule.New("news", 5*time.Minute, rules.News, newsservice.New(market, state).Evaluate)
	rules.Created = func(r *rule.Rule) {
		switch r.Kind {
		case rule.KindDaily:
			dailyRules.Kick()
		case rule.KindNews:
			newsRules.Kick()
		}
	}
	if err := rules.Restore(ctx); err != nil {
		return fmt.Errorf("restore rules: %w", err)
	}

	router := httpx.NewRouter()
	rulecontroller.New(rules).Register(router)
	alertcontroller.New(alerts).Register(router)
	dailycontroller.New(rules, daily).Register(router)
	enginecontroller.New(engine, settings.EvalToken).Register(router)
	web.Register(router)
	if settings.AzureEndpoint != "" && settings.AzureDeployment != "" && settings.AzureKey != "" {
		model := openai.New(settings.AzureEndpoint, settings.AzureDeployment, settings.AzureKey)
		assistantcontroller.New(assistantservice.New(model, assistantservice.Platform{
			Rules: rules, Alerts: alerts, Backtester: daily, Prices: market,
		})).Register(router)
	}

	workers, stopWorkers := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer stopWorkers()
	wg.Go(func() { engineworker.Flush(workers, engine) })
	if settings.APIKey != "" {
		wg.Go(func() { dailyRules.Run(workers) })
		wg.Go(func() { newsRules.Run(workers) })
		wg.Go(func() { engineworker.Warmup(workers, engine, market) })
		if settings.Feed {
			feed := marketworker.NewFeed(settings.APIKey, settings.FeedSymbolLimit, engine)
			wg.Go(func() { feed.Run(workers) })
		}
	} else {
		slog.Warn("TWELVEDATA_API_KEY is not set: no market data, eval ticks only")
	}

	server := &http.Server{
		Addr: settings.Addr, Handler: router,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute,
		BaseContext: func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
	}
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	slog.Info("listening", "addr", settings.Addr)

	select {
	case err := <-failed:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	stopErr := server.Shutdown(shutdown)
	return errors.Join(stopErr, engine.Flush(shutdown))
}
