package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/fastcrm/qcore/internal/collector"
	"github.com/fastcrm/qcore/internal/gsync"
	"github.com/fastcrm/qcore/internal/modules"
	"github.com/fastcrm/qcore/internal/modules/questions"
	"github.com/fastcrm/qcore/internal/modules/releaseemails"
	"github.com/fastcrm/qcore/internal/modules/signin"
	"github.com/fastcrm/qcore/internal/modules/version"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
	"github.com/fastcrm/qcore/web"
)

// settings are what the server starts with when no flag says otherwise.
type settings struct {
	dataDir, addr, publicURL, clientIPHeader string
}

// hostSettings reads what the computer running the server says through the
// environment. Railway has no place for flags: it names the port, the web
// address and the attached volume there. With no volume on Railway dataDir is
// empty, because data kept inside its container is gone at the next deploy.
func hostSettings(env func(string) string) settings {
	s := settings{dataDir: "./qcore-data", addr: ":8080",
		publicURL: env("QCORE_PUBLIC_URL"), clientIPHeader: env("QCORE_CLIENT_IP_HEADER")}
	if port := env("PORT"); port != "" {
		s.addr = ":" + port
	}
	if env("RAILWAY_PROJECT_ID") == "" {
		return s
	}
	s.dataDir = env("RAILWAY_VOLUME_MOUNT_PATH")
	if domain := env("RAILWAY_PUBLIC_DOMAIN"); s.publicURL == "" && domain != "" {
		s.publicURL = "https://" + domain
	}
	if s.clientIPHeader == "" {
		s.clientIPHeader = "X-Real-IP"
	}
	return s
}

// formAddress is where a form to the makers goes, by the setting of that name:
// see collector.Address.
func formAddress(name, builtIn string) string {
	setting, set := os.LookupEnv(name)
	return collector.Address(setting, set, builtIn)
}

func main() {
	if len(os.Args) > 1 {
		if command := commands[os.Args[1]]; command != nil {
			command(os.Args[2:])
			return
		}
	}
	host := hostSettings(os.Getenv)
	dataDir := flag.String("datadir", host.dataDir, "directory for the databases")
	addr := flag.String("addr", host.addr, "listen address")
	publicURL := flag.String("public-url", host.publicURL, "address people use to reach this server, for Google sign-in")
	openSignup := flag.Bool("open-signup", os.Getenv("QCORE_OPEN_SIGNUP") == "true",
		"let anyone create an account; without it only the first one can be made")
	ownerEmail := flag.String("owner-email", os.Getenv("QCORE_OWNER_EMAIL"),
		"make this owner's account at the first start, with a temporary password in the log")
	clientIPHeader := flag.String("client-ip-header", host.clientIPHeader,
		"header in which your reverse proxy puts the visitor's address, such as X-Real-IP")
	flag.Parse()
	if *dataDir == "" {
		log.Fatal("No volume is attached, so the data would be lost at the next deploy. " +
			"In Railway, attach a volume to this service with the mount path /data, then deploy again. See docs/railway.md.")
	}

	manager, err := tenant.NewManager(*dataDir)
	if err != nil {
		log.Fatalf("open data directory %s: %v", *dataDir, err)
	}
	defer func() {
		if err := manager.Close(); err != nil {
			log.Printf("close databases: %v", err)
		}
	}()

	url := *publicURL
	if url == "" {
		url = "http://localhost" + *addr
	}
	app, err := platform.New(manager, platform.Config{
		DataDir: *dataDir, OpenSignup: *openSignup, ClientIPHeader: *clientIPHeader,
		ResetEmails: formAddress("QCORE_RESET_EMAILS", signin.ResetURL),
	}, append(modules.All(gsync.Config{
		ClientID: os.Getenv("QCORE_GOOGLE_CLIENT_ID"), ClientSecret: os.Getenv("QCORE_GOOGLE_CLIENT_SECRET"),
		Endpoint: os.Getenv("QCORE_GOOGLE_ENDPOINT"), PublicURL: url, DataDir: *dataDir,
		Relay: os.Getenv("QCORE_GOOGLE_RELAY"),
	}), version.Module(version.FromEnv(), *dataDir),
		releaseemails.Module(formAddress("QCORE_RELEASE_EMAILS", collector.URL)),
		questions.Module(formAddress("QCORE_QUESTIONS", questions.URL)))...)
	if err != nil {
		log.Fatalf("start modules: %v", err)
	}
	defer func() {
		if err := app.Close(); err != nil {
			log.Printf("close modules: %v", err)
		}
	}()
	// Before the server answers, so that nobody else can make the first account.
	password, hasAccount, err := signin.MakeOwner(context.Background(), app, *ownerEmail)
	switch {
	case err != nil:
		log.Fatalf("make the owner's account: %v", err)
	case password != "":
		fmt.Printf("Account made for %s.\nTemporary password: %s\nSign in with it, then change it under Account.\n", *ownerEmail, password)
	case !hasAccount && !*openSignup && os.Getenv("RAILWAY_PROJECT_ID") != "":
		log.Fatal("No owner email is set, so whoever opened the address first would own this CRM. " +
			"In Railway, add the variable QCORE_OWNER_EMAIL with your email to this service, then deploy again. See docs/railway.md.")
	}
	go app.RunJobs(context.Background())

	mux := http.NewServeMux()
	mux.Handle("/v1/", app)
	mux.Handle("/public/", app)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Write(web.Page)
	})
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Write(web.Icon)
	})

	log.Printf("listening on %s (datadir=%s)", *addr, *dataDir)
	server := &http.Server{Addr: *addr, Handler: mux,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
	log.Fatal(server.ListenAndServe())
}
