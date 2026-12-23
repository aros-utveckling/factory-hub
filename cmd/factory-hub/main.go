package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/images"
	"github.com/aros-utveckling/factory-hub/internal/roles"
	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/version"
	"github.com/aros-utveckling/factory-hub/internal/web"
	"github.com/aros-utveckling/house-auth-client"
)

// settingServiceSecret is the settings-table key factory-hub's homeauth
// service secret is cached under between boots (see registerWithHomeauth).
const settingServiceSecret = "homeauth_service_secret"

func main() {
	if err := run(); err != nil {
		log.Fatalf("factory-hub: %v", err)
	}
}

func run() error {
	for _, arg := range os.Args[1:] {
		switch arg {
		case "--version", "-v":
			fmt.Printf("factory-hub %s (%s)\n", version.Version, version.Commit)
			return nil
		case "--help", "-h":
			printUsage()
			return nil
		default:
			return fmt.Errorf("unknown argument %q\nrun factory-hub --help for usage", arg)
		}
	}

	dataDir := envOr("FACTORY_HUB_DATA_DIR", "./data")
	addr := envOr("FACTORY_HUB_ADDR", ":8080")
	authURL := envOr("AUTH_URL", authclient.DefaultServerURL)
	serviceKey := envOr("AUTH_SERVICE_KEY", "factory-hub")
	serviceURL := envOr("AUTH_SERVICE_URL", "https://factory-hub.kallsaby.se/")
	serviceSecret := os.Getenv("AUTH_SERVICE_SECRET")
	insecureCookies := os.Getenv("FACTORY_HUB_INSECURE_COOKIES") == "1"

	st, err := store.Open(dataDir, nil)
	if err != nil {
		return err
	}
	defer st.Close()

	base, err := url.Parse(serviceURL)
	if err != nil {
		return fmt.Errorf("parse AUTH_SERVICE_URL: %w", err)
	}
	redirectURI := base.JoinPath("oidc/callback").String()

	secret, err := registerWithHomeauth(context.Background(), st, authURL, serviceKey, serviceURL, redirectURI, serviceSecret)
	if err != nil {
		return fmt.Errorf("register with homeauth: %w", err)
	}

	// The default image folder is the hub's own and is made here. A folder
	// set by the variable is never created or touched at start (R37).
	var imageFolder *images.Folder
	if dir := os.Getenv("FACTORY_HUB_IMAGE_DIR"); dir != "" {
		imageFolder = images.New(dir)
	} else {
		var ierr error
		imageFolder, ierr = images.NewDefault(dataDir)
		if ierr != nil {
			log.Printf("factory-hub: image folder: %v (images unavailable until fixed)", ierr)
		}
	}

	srv := web.New(web.Config{
		Images:          imageFolder,
		Addr:            addr,
		AuthURL:         authURL,
		ServiceKey:      serviceKey,
		ServiceSecret:   secret,
		RedirectURI:     redirectURI,
		InsecureCookies: insecureCookies,
	}, st)

	// Leases that were active when the server stopped get a full lease
	// length from now, before anything can expire them (TQ-35).
	if err := st.ResumeLeases(); err != nil {
		return fmt.Errorf("resume leases: %w", err)
	}
	sweepCtx, stopSweeper := context.WithCancel(context.Background())
	defer stopSweeper()
	go srv.RunSweeper(sweepCtx, 10*time.Second)

	done := make(chan os.Signal, 1)
	signal.Notify(done, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		log.Printf("factory-hub %s (%s) listening on %s (auth: %s, service: %s, data: %s)", version.Version, version.Commit, addr, authURL, serviceKey, dataDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("factory-hub stopped: %v", err)
		}
	}()

	<-done
	log.Println("factory-hub shutting down…")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
}

// registerWithHomeauth performs factory-hub's full-sync role registration
// with homeauth on every boot (see authclient.Client.RegisterService) and
// returns the service secret to authenticate with afterwards.
//
// The secret homeauth issues is shown exactly once, at this service_key's
// very first-ever registration, so it's cached in the settings table and
// reused on every later boot. secretOverride (AUTH_SERVICE_SECRET) exists
// only to recover from a lost or rotated secret — set it once to force
// re-adopting a specific secret, then it's cached the same way.
func registerWithHomeauth(ctx context.Context, st *store.Store, authURL, serviceKey, serviceURL, redirectURI, secretOverride string) (string, error) {
	secret := secretOverride
	if secret == "" {
		stored, _, err := st.GetSetting(settingServiceSecret)
		if err != nil {
			return "", fmt.Errorf("read stored service secret: %w", err)
		}
		secret = stored
	}

	client := authclient.NewClient(authURL)
	issued, err := client.RegisterService(ctx, authclient.ServiceRegistration{
		ServiceKey:   serviceKey,
		URL:          serviceURL,
		Roles:        roles.All,
		RedirectURIs: []string{redirectURI},
	}, secret)
	if err != nil {
		return "", err
	}
	if issued != "" {
		secret = issued
	}
	if secret == "" {
		return "", fmt.Errorf("homeauth issued no service secret for %q — this shouldn't happen on a fresh service_key", serviceKey)
	}

	if err := st.SetSetting(settingServiceSecret, secret); err != nil {
		return "", fmt.Errorf("persist service secret: %w", err)
	}
	return secret, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func printUsage() {
	fmt.Fprint(os.Stdout, `factory-hub - web app skeleton (homeauth + SQLite + htmx)

Usage:
  factory-hub [--version]

Configuration is env-only; anything not listed here lives in the SQLite
database (settings table), not in config files:
  FACTORY_HUB_DATA_DIR          directory holding factory-hub.db (default: ./data)
  FACTORY_HUB_IMAGE_DIR         directory for images in session messages; it must hold
                                 the file .factory-hub-images, which you create once
                                 on the mounted disk (default: <data dir>/images,
                                 made by the hub)
  FACTORY_HUB_ADDR              web listen address (default: :8080)
  AUTH_URL                       homeauth base URL (default: `+authclient.DefaultServerURL+`)
  AUTH_SERVICE_KEY               this service's homeauth service_key (default: factory-hub)
  AUTH_SERVICE_URL               the URL registered with homeauth, where its
                                 dashboard sends users on launch; the OpenID
                                 Connect callback is <this>/oidc/callback
                                 (default: https://factory-hub.kallsaby.se/)
  AUTH_SERVICE_SECRET            override the cached homeauth service secret;
                                 only needed to recover from a lost/rotated one
  FACTORY_HUB_INSECURE_COOKIES  set to 1 to drop the Secure cookie flag, for
                                 plain-HTTP local development only

On every boot, factory-hub registers itself and its roles ("user", "admin")
with homeauth (POST /services/register) and caches the secret homeauth issues
in its own database. Sign-in — via homeauth's OpenID Connect flow or a click
on homeauth's dashboard — is only granted to accounts
homeauth reports as holding the "user" role, which an admin grants from
homeauth's own admin console, not from this app.
`)
}
