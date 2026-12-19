package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wib3/paysplit/internal/authn"
	"github.com/wib3/paysplit/internal/config"
	"github.com/wib3/paysplit/internal/destinations"
	"github.com/wib3/paysplit/internal/flutterwave"
	"github.com/wib3/paysplit/internal/httpapi"
	"github.com/wib3/paysplit/internal/kyc"
	"github.com/wib3/paysplit/internal/payaza"
	"github.com/wib3/paysplit/internal/payout"
	"github.com/wib3/paysplit/internal/salary"
	"github.com/wib3/paysplit/internal/squad"
)

func main() {
	if err := run(); err != nil {
		slog.Error("api stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	pool, err := pgxpool.New(context.Background(), cfg.DatabaseURL)
	if err != nil {
		// The underlying error may contain connection details; avoid logging it.
		return errors.New("configure database pool: check DATABASE_URL")
	}
	defer pool.Close()

	var tokenVerifier httpapi.AccessTokenVerifier
	if cfg.SupabaseURL != "" {
		verifyCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		tokenVerifier, err = authn.NewSupabaseVerifier(verifyCtx, cfg.SupabaseURL)
		cancel()
		if err != nil {
			return errors.New("configure Supabase token verification: check SUPABASE_URL and project OpenID settings")
		}
	}

	kycStore := kyc.NewPostgresStore(pool)
	salaryStore, err := salary.NewStore(pool)
	if err != nil {
		return errors.New("configure salary engine")
	}
	options := httpapi.RouterOptions{
		Dojah: httpapi.DojahWebhookOptions{
			Secret:      cfg.DojahWebhookSecret,
			Environment: cfg.DojahEnvironment,
			Recorder:    kycStore,
		},
		KYCSession: httpapi.KYCSessionOptions{
			Verifier:    tokenVerifier,
			Registrar:   kycStore,
			Environment: cfg.DojahEnvironment,
			AppID:       cfg.DojahAppID,
			PublicKey:   cfg.DojahPublicKey,
			WidgetID:    cfg.DojahWidgetID,
		},
		Product: httpapi.ProductOptions{
			Verifier:      tokenVerifier,
			KYC:           kycStore,
			Destinations:  destinations.NewStore(pool),
			Salary:        salaryStore,
			Environment:   cfg.DojahEnvironment,
			OperatorToken: cfg.SquadPayInCheckToken,
		},
	}
	if cfg.SquadTestSecretKey != "" {
		options.SquadPayInCheck = httpapi.SquadPayInCheckOptions{
			Checker: squad.NewSandboxClient(cfg.SquadTestSecretKey, cfg.SquadTestCustomerID),
			Token:   cfg.SquadPayInCheckToken,
		}
		options.Product.SquadPayIn = options.SquadPayInCheck.Checker
	}
	if cfg.PayoutProvider != "" {
		payoutStore := payout.NewStore(pool)
		var client payout.TransferClient
		var provider string
		switch cfg.PayoutProvider {
		case "squad":
			client, provider = squad.NewTransferClient(cfg.SquadTestSecretKey), "squad"
		case "payaza":
			pin, err := strconv.ParseInt(cfg.PayazaTransactionPIN, 10, 64)
			if err != nil {
				return errors.New("configure Payaza: PAYAZA_TRANSACTION_PIN must be numeric")
			}
			client, provider = payaza.NewClient(payaza.Config{
				PublicKey:        cfg.PayazaPublicKey,
				TenantID:         cfg.PayazaTenantID,
				AuthScheme:       cfg.PayazaAuthScheme,
				AccountReference: cfg.PayazaAccountRef,
				PIN:              pin,
				Environment:      cfg.PayazaEnvironment,
				Sender: payaza.Sender{
					Name: cfg.PayazaSenderName, Phone: cfg.PayazaSenderPhone, Address: cfg.PayazaSenderAddress,
				},
			}), "payaza"
		case "flutterwave":
			client, provider = flutterwave.NewClient(flutterwave.Config{
				SecretKey: cfg.FlutterwaveSecretKey,
			}), "flutterwave"
		}
		referencePrefix := ""
		if provider == "squad" {
			// Squad requires the merchant ID to be appended to the reference.
			referencePrefix = cfg.SquadTestCustomerID + "_"
		}
		options.Product.Payout = payout.NewService(payoutStore, salaryStore, client, provider, cfg.DojahEnvironment, referencePrefix)
	}
	server := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           httpapi.NewRouterWithOptions(pool, logger, options),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("http server starting", "port", cfg.Port, "environment", cfg.Environment)
		serverErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve http: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown http server: %w", err)
		}
		return nil
	}
}
