package main

import (
	"flag"
	"log"
	"net/http"
	"os"

	"ugreen-connect/control-plane/internal/api"
	"ugreen-connect/control-plane/internal/store"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "listen address (put behind Caddy/Nginx HTTPS in production)")
	dbPath := flag.String("db", "control-plane.db", "SQLite database path")
	teamName := flag.String("team-name", "Default Team", "initial team name (used only on first start)")
	plan := flag.String("plan", "free", "initial team plan: free or pro (used only on first start)")
	adminUser := flag.String("admin-user", "admin", "initial admin username (used only on first start)")
	bootstrapOnly := flag.Bool("bootstrap-only", false, "initialize database and default admin then exit")
	flag.Parse()

	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()

	created, err := st.BootstrapDefaultTeamAndAdmin(*teamName, *plan, *adminUser, os.Getenv("CONTROL_PLANE_ADMIN_PASSWORD"))
	if err != nil {
		log.Fatalf("bootstrap: %v", err)
	}
	if created {
		log.Printf("bootstrapped team=%q plan=%s admin=%s", *teamName, *plan, *adminUser)
	}
	if *bootstrapOnly {
		log.Printf("bootstrap complete, exiting")
		return
	}

	log.Printf("control-plane listening on %s (db=%s)", *listen, *dbPath)
	log.Fatal(http.ListenAndServe(*listen, api.NewServer(st)))
}
