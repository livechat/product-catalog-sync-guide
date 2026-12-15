package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/livechat/product-catalog-sync-guide/internal/bigcommerce"
	"github.com/livechat/product-catalog-sync-guide/internal/catalogsync"
	"github.com/livechat/product-catalog-sync-guide/internal/config"
	"github.com/livechat/product-catalog-sync-guide/internal/httpapi"
	"github.com/livechat/product-catalog-sync-guide/internal/state"
	"github.com/livechat/product-catalog-sync-guide/internal/textapi"
)

const usage = `Usage: catalog-sync <command> [flags]

Commands:
  serve
        Run the sync service: a full sync at startup and on FULL_SYNC_INTERVAL,
        incremental syncs on INCREMENTAL_SYNC_INTERVAL, and the BigCommerce
        webhook endpoint when WEBHOOK_SECRET is set.
  once full|incremental [--dry-run] [--output output/products.json] [--allow-mass-delete]
        Run one sync and exit. --dry-run writes the catalog preview without
        contacting Text.
  register-webhooks
        Register the BigCommerce product webhooks at WEBHOOK_PUBLIC_URL.

Configuration is read from the environment; see .env.example.
`

func Run(ctx context.Context, args []string, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)

		return errors.New("missing command")
	}

	log := slog.New(slog.NewJSONHandler(stderr, nil))

	switch args[0] {
	case "-h", "-help", "--help", "help":
		fmt.Fprint(stderr, usage)

		return nil
	case "serve":
		if len(args) > 1 {
			return errors.New("serve takes no arguments")
		}

		cfg, err := config.Load(true)
		if err != nil {
			return err
		}

		ln, err := net.Listen("tcp", cfg.ListenAddr)
		if err != nil {
			return err
		}

		return serve(ctx, cfg, ln, log)
	case "once":
		return once(ctx, args[1:], stderr, log)
	case "register-webhooks":
		if len(args) > 1 {
			return errors.New("register-webhooks takes no arguments")
		}

		return registerWebhooks(ctx, log)
	default:
		fmt.Fprint(stderr, usage)

		return fmt.Errorf("unknown command %q", args[0])
	}
}

func once(ctx context.Context, args []string, stderr io.Writer, log *slog.Logger) error {
	flags := flag.NewFlagSet("once", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dry := flags.Bool("dry-run", false, "fetch and validate, write the preview file, and skip Text and state")
	output := flags.String("output", "output/products.json", "path of the dry-run catalog preview")
	allow := flags.Bool("allow-mass-delete", false, "delete stale products even beyond MAX_DELETE_FRACTION")

	// Flags may come before or after the mode.
	if err := flags.Parse(args); err != nil {
		return helpOK(err)
	}

	if flags.NArg() == 0 {
		return errors.New("once needs a mode: full or incremental")
	}

	mode := catalogsync.Mode(flags.Arg(0))
	if mode != catalogsync.Full && mode != catalogsync.Incremental {
		return fmt.Errorf("unknown mode %q: use full or incremental", flags.Arg(0))
	}

	if err := flags.Parse(flags.Args()[1:]); err != nil {
		return helpOK(err)
	}

	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}

	cfg, err := config.Load(!*dry)
	if err != nil {
		return err
	}

	if !*dry {
		unlock, err := state.Lock(cfg.StateFile)
		if errors.Is(err, state.ErrLocked) {
			return fmt.Errorf("serve is running; stop it first (%w)", err)
		}

		if err != nil {
			return err
		}
		defer unlock()
	}

	_, err = newRunner(cfg, log).Run(ctx, catalogsync.Request{Mode: mode, DryRun: *dry, Output: *output, AllowMassDelete: *allow})

	return err
}

func helpOK(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}

	return err
}

func registerWebhooks(ctx context.Context, log *slog.Logger) error {
	cfg, err := config.Load(false)
	if err != nil {
		return err
	}

	if err := cfg.ValidateWebhookRegistration(); err != nil {
		return err
	}

	destination := strings.TrimRight(cfg.WebhookPublicURL, "/") + "/webhooks/bigcommerce"
	results, err := storeClient(cfg).RegisterWebhooks(ctx, destination, cfg.WebhookSecret)
	for _, r := range results {
		log.Info("webhook", "scope", r.Scope, "action", r.Action)
	}

	if err != nil {
		return err
	}

	log.Info("webhooks registered", "destination", destination)

	return nil
}

func storeClient(cfg config.Config) *bigcommerce.Client {
	return &bigcommerce.Client{BaseURL: cfg.BigCommerceURL, StoreHash: cfg.StoreHash, Token: cfg.AccessToken, HTTP: httpapi.New(cfg.HTTPTimeout)}
}

func newRunner(cfg config.Config, log *slog.Logger) *catalogsync.Runner {
	return &catalogsync.Runner{
		Store:             storeClient(cfg),
		Text:              &textapi.Client{BaseURL: cfg.TextURL, Auth: cfg.TextAuth, CatalogID: cfg.TextCatalogID, HTTP: httpapi.New(cfg.HTTPTimeout)},
		StateFile:         cfg.StateFile,
		PollInterval:      cfg.PollInterval,
		ImportTimeout:     cfg.ImportTimeout,
		MaxDeleteFraction: cfg.MaxDeleteFraction,
		Log:               log,
		Now:               time.Now,
	}
}
