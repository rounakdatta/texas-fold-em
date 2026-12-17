// Package main is texas-fold-em, a long-running HTTP broker that holds a
// Fold refresh token and issues short-lived access tokens to downstream
// consumers on demand.
//
// Design contract (see README):
//   - POST /init  seeds or re-seeds the refresh chain.
//   - GET  /token returns a currently-valid access token + device hash + user UUID.
//   - GET  /health is an unauthenticated status probe.
//
// Reliability contract:
//   - State is persisted atomically (temp-file + fsync + rename). A mid-write
//     crash cannot corrupt the refresh chain.
//   - Concurrent /token callers coalesce into a single upstream refresh.
//   - A background keep-warm loop refreshes ahead of expiry so consumers
//     rarely pay refresh latency.
//   - SIGINT/SIGTERM trigger a graceful drain with a configurable grace
//     period; in-flight requests get to finish.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	// Embed the IANA timezone database in the binary so time.LoadLocation
	// works for every zone regardless of the base image (the classifier maps
	// a foreign charge's currency to its local timezone for meal inference).
	_ "time/tzdata"

	"github.com/rounakdatta/texas-fold-em/internal/integration"
	"github.com/rounakdatta/texas-fold-em/internal/integration/bills"
	"github.com/rounakdatta/texas-fold-em/internal/integration/classifier"
	"github.com/rounakdatta/texas-fold-em/internal/integration/cron"
	"github.com/rounakdatta/texas-fold-em/internal/integration/feedback"
	"github.com/rounakdatta/texas-fold-em/internal/integration/firefly"
	"github.com/rounakdatta/texas-fold-em/internal/integration/fold"
	"github.com/rounakdatta/texas-fold-em/internal/integration/llm"
	"github.com/rounakdatta/texas-fold-em/internal/integration/ui"
)

// Version is baked in at build time via -ldflags. Defaults to "dev".
var Version = "dev"

func main() {
	if err := run(); err != nil {
		// Use a plain fmt here — logger may not be initialised yet.
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := LoadConfig()
	if err != nil {
		return err
	}

	log := newLogger(cfg.LogLevel).With("service", "texas-fold-em", "version", Version)
	log.Info("starting",
		"listen", cfg.ListenAddr,
		"state_path", cfg.StatePath,
		"api_base", cfg.APIBase,
		"refresh_lead", cfg.RefreshLead,
		"keepwarm_every", cfg.KeepWarmEvery,
	)

	store, err := OpenStore(cfg.StatePath)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}

	if s := store.Get(); s.Seeded() {
		log.Info("loaded existing state",
			"expires_at", s.ExpiresAt,
			"updated_at", s.UpdatedAt,
		)
	} else {
		log.Warn("state is empty — POST /init before consumers can fetch tokens")
	}

	client := NewFoldClient(cfg.APIBase, cfg.HTTPTimeout)
	broker := NewBroker(store, client, log, cfg.RefreshLead)
	srv := NewServer(broker, cfg.BrokerKey, cfg.AdminKey, log)

	// Root ctx cancels on SIGINT/SIGTERM. Created early so the optional
	// integration cron goroutine below can attach to the same lifecycle
	// as the broker keepwarm and the http server.
	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var wg sync.WaitGroup

	// Optional fold→firefly integration. Only fires when explicitly enabled
	// via TEXAS_FOLDEM_INTEGRATION_ENABLED — on a stock deploy this code
	// path stays cold and the broker continues to behave exactly as before.
	if cfg.IntegrationEnabled {
		intLog := log.With("component", "integration")
		intLog.Info("opening integration db", "path", cfg.StagingDBPath)
		intDB, err := integration.Open(context.Background(), cfg.StagingDBPath)
		if err != nil {
			return fmt.Errorf("open integration db: %w", err)
		}
		// Closed during graceful shutdown alongside the http server.
		defer func() {
			if err := intDB.Close(); err != nil {
				intLog.Warn("integration db close", "err", err)
			}
		}()
		srv.SetIntegration(intDB)
		// The classifier learns from what a person did with its suggestions
		// (review_feedback). Decisions made before that table existed are
		// seeded from the staged rows once, so it starts from months of
		// history rather than from nothing. A no-op on every later start.
		if n, err := feedback.BackfillFeedback(context.Background(), intDB.DB); err != nil {
			intLog.Warn("feedback backfill failed; continuing", "err", err)
		} else if n > 0 {
			intLog.Info("feedback backfilled from past decisions", "rows", n)
		}

		// Firefly read-side client + syncer. The PAT is sourced from the
		// firefly-pat key of the Bitwarden-synced texas-fold-em-credentials
		// Secret in production deploys.
		fireflyClient := firefly.NewClient(cfg.FireflyBase, cfg.FireflyPAT, nil)
		fireflySyncer := integration.NewSyncer(intDB, fireflyClient, intLog)
		srv.SetFireflySyncer(fireflySyncer)

		// Firefly accounts mirror — firefly's real asset/expense/revenue
		// account list. Feeds the deterministic source resolver so a card
		// the user just created in firefly is matchable with no transaction
		// history. Refreshed each cron tick and via POST /admin/firefly/accounts/sync.
		fireflyAccountsSyncer := integration.NewFireflyAccountsSyncer(intDB, fireflyClient, intLog)
		srv.SetFireflyAccountsSyncer(fireflyAccountsSyncer)

		// Fold read-side client + staging syncer. Bridges the broker's
		// access tokens into the data-side fold endpoint via a closure;
		// keeps the broker's auth-side client and the integration's
		// data-side client physically separate.
		foldClient := fold.NewClient(cfg.APIBase, func(ctx context.Context) (fold.AccessToken, error) {
			tok, err := broker.Token(ctx)
			if err != nil {
				return fold.AccessToken{}, err
			}
			return fold.AccessToken{
				AccessToken: tok.AccessToken,
				DeviceHash:  tok.DeviceHash,
				UserUUID:    tok.UserUUID,
				ExpiresAt:   tok.ExpiresAt,
			}, nil
		}, nil)
		foldSyncer := integration.NewFoldSyncer(intDB, foldClient, intLog)
		srv.SetFoldSyncer(foldSyncer)

		foldAccountsSyncer := integration.NewFoldAccountsSyncer(intDB, foldClient, intLog)
		srv.SetFoldAccountsSyncer(foldAccountsSyncer)

		// Deterministic classifier (Tiers 1+2). Tier-3 attaches below if
		// an LLM API key is configured.
		cls := classifier.New(intDB.DB, intLog, classifier.DefaultConfidenceThreshold, 10)
		// Fan out Tier-3 across a bounded worker pool so a scope=all
		// backfill finishes in minutes instead of hours (the LLM call is
		// the per-row bottleneck and holds no DB connection).
		cls.SetConcurrency(cfg.ClassifyConcurrency)

		llmEnabled := false
		if cfg.LLMAPIKey != "" {
			llmClient := llm.NewClient(cfg.LLMAPIKey, cfg.LLMModel, cfg.LLMBaseURL, nil)
			llmClient.SetLogger(intLog.With("component", "llm"))
			llmClient.SetTimeout(cfg.LLMTimeout)
			llmClient.SetMaxTokens(cfg.LLMMaxTokens)
			llmClient.SetReasoningEffort(cfg.LLMReasoningEffort)
			cls.SetLLM(llmClient)
			// The picker's suggested places answer while someone types: a
			// quicker model, a short reply, no thinking, and a clock of its own.
			fast := llmClient.WithOverrides(cfg.LLMFastModel, "none")
			fast.SetMaxTokens(600)
			fast.SetTimeout(15 * time.Second)
			fast.SetThinkingFallback("low") // a model that must think: as little as it can
			fast.SetLogger(intLog.With("component", "llm-fast"))
			cls.SetFastLLM(fast)
			// A place it can't place is looked up on the web: slower (a
			// search is seconds), so asked seldom and kept a month.
			if cfg.PlacesLookup {
				look := llmClient.WithOverrides(firstNonEmpty(cfg.LLMLookupModel, fast.Model()), "none")
				look.SetTimeout(40 * time.Second)
				look.SetThinkingFallback("low")
				look.SetLogger(intLog.With("component", "llm-lookup"))
				cls.SetLookupLLM(look)
			}
			llmEnabled = true
		}
		srv.SetClassifier(cls)

		// Pusher — firefly write side. Read-only kill-switch propagated
		// from cfg. The Pusher refuses confirmed writes when readOnly,
		// but preview (?confirm=false) still works for inspection.
		// Active-learning hook: every successful push reinforces
		// merchant_lookup so the next fold txn from the same merchant
		// auto-classifies via Tier 1.
		pusher := integration.NewPusher(intDB, fireflyClient, intLog, cfg.FireflyReadOnly)
		pusher.SetLearner(cls)
		// Eager mirror: after a successful push, fetch the just-created
		// firefly journal back into firefly_txns immediately. Makes
		// human corrections (description, tags, etc.) visible to the
		// next classify cycle within seconds instead of waiting for the
		// hourly /admin/firefly/sync tick.
		pusher.SetEagerSyncer(fireflySyncer)
		srv.SetPusher(pusher)

		// Review UI. Auth mode chosen by config: UICookie for local dev
		// (cookie set via /login?key=<admin>), UIBypass for
		// production where the cluster ingress runs tinyauth ForwardAuth.
		uiAuth := ui.AuthModeBypass
		if cfg.UICookieAuth {
			uiAuth = ui.AuthModeCookie
		}
		uiHandler, err := ui.New(intDB.DB, pusher, intLog, cfg.AdminKey, uiAuth)
		if err != nil {
			return fmt.Errorf("ui handler: %w", err)
		}
		// Public firefly URL (optional) → review UI deep-links pushed rows
		// to their firefly transaction. Classifier wired so the UI can
		// reclassify selected rows on demand.
		uiHandler.SetFireflyPublicURL(cfg.FireflyPublicURL)
		uiHandler.SetClassifier(cls)
		uiHandler.SetFireflyAccountsSyncer(fireflyAccountsSyncer)
		srv.SetUI(uiHandler)

		intLog.Info("integration ready",
			"firefly_base", cfg.FireflyBase,
			"fold_base", cfg.APIBase,
			"tier3_llm", llmEnabled,
			"llm_model", cfg.LLMModel,
			"llm_base_url", cfg.LLMBaseURL,
			"firefly_readonly", cfg.FireflyReadOnly,
			"ui_auth", uiAuthLabel(uiAuth),
			"classify_concurrency", cfg.ClassifyConcurrency,
			"periodic_sync_every", cfg.PeriodicSyncEvery,
			"llm_reasoning_effort", cfg.LLMReasoningEffort,
			"resuggest_every", cfg.ResuggestEvery,
			"bills_every", cfg.BillsEvery,
			"endpoints", []string{
				"POST /admin/firefly/sync",
				"POST /admin/firefly/accounts/sync",
				"POST /admin/fold/sync",
				"POST /admin/fold/accounts/sync",
				"POST /admin/classify",
				"POST /admin/push/{fold_uuid}",
				"GET  / (the review UI; /admin/ui/… redirects)",
			},
		)

		// Periodic sync cron. Disabled when PeriodicSyncEvery is 0
		// (cron.PeriodicSync is also self-disabling on that value, but
		// we skip the goroutine spawn entirely for cleanliness).
		if cfg.PeriodicSyncEvery > 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cron.PeriodicSync(rootCtx, foldSyncer, foldAccountsSyncer, fireflyAccountsSyncer, cls, cfg.PeriodicSyncEvery, cfg.PeriodicSyncLimit, intLog)
			}()
		}
		// Continuous re-suggestion: waiting cards improve as corrections
		// arrive and when the engine gets better. Needs the model.
		if cfg.ResuggestEvery > 0 && llmEnabled {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cron.Resuggest(rootCtx, cls, cfg.ResuggestEvery, cfg.ResuggestLimit, intLog)
			}()
		}
		if cfg.BillsEvery > 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				bills.NewSyncer(intDB.DB, foldClient, intLog).Run(rootCtx, cfg.BillsEvery)
			}()
		}
	}

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// Spawn background workers. wg (declared earlier) tracks them so
	// we don't return from run() while they're still running.
	wg.Add(1)
	go func() {
		defer wg.Done()
		broker.KeepWarm(rootCtx, cfg.KeepWarmEvery)
	}()

	// Listen in its own goroutine so the main goroutine can orchestrate
	// shutdown on signal.
	serverErr := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		log.Info("http server listening", "addr", cfg.ListenAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- fmt.Errorf("http server: %w", err)
			return
		}
		serverErr <- nil
	}()

	// Wait for signal OR server crash, whichever comes first.
	select {
	case <-rootCtx.Done():
		log.Info("shutdown signal received", "signal", rootCtx.Err())
	case err := <-serverErr:
		if err != nil {
			log.Error("http server failed", "err", err)
			stop() // cascade cancel to keep-warm
			wg.Wait()
			return err
		}
	}

	// Graceful drain. We give in-flight requests up to ShutdownGrace to
	// finish, then force-close whatever remains.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownGrace)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		log.Warn("http shutdown did not drain in time", "err", err)
	}

	// Cancel root context (if the signal arm didn't already) so KeepWarm exits.
	stop()
	wg.Wait()
	log.Info("shutdown complete")
	return nil
}

// uiAuthLabel renders the auth mode for log output.
func uiAuthLabel(m ui.AuthMode) string {
	if m == ui.AuthModeCookie {
		return "cookie (local-dev)"
	}
	return "bypass (relies on upstream proxy auth, e.g. tinyauth)"
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: lvl,
		// Keep time in RFC3339 with ms — useful for cross-correlating with
		// Fold's X-Request-ID in their logs.
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				a.Value = slog.StringValue(time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
			}
			return a
		},
	})
	return slog.New(h)
}

// firstNonEmpty is the first of its arguments that isn't blank.
func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}
