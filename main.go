package main

import (
	"context"
	"flag"
	"log"
	"net"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/dispatcher"
	"nexus-hub-core/printer"
	"nexus-hub-core/scheduler"
	"nexus-hub-core/web"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// Version information injected by CI/CD via ldflags
var (
	Version   = "dev"
	GitCommit = "unknown"
	BuildDate = "unknown"
)

func main() {
	// 0. Version info
	log.Printf("Nexus Hub Core v%s (commit: %s, built: %s)", Version, GitCommit, BuildDate)

	// 1. Command line flags
	isDebug := flag.Bool("debug", false, "enable debug logging")
	versionFlag := flag.Bool("version", false, "show version information")
	snapshot := flag.String("snapshot", "", "create offline database and uploads snapshot in a new directory")
	verify := flag.String("verify-snapshot", "", "verify a snapshot without starting core")
	restore := flag.String("restore", "", "snapshot directory to restore with -into")
	into := flag.String("into", "", "new directory for restored data")
	backup := flag.String("backup", "", "write SQLite snapshot to a new file and exit")
	probe := flag.Bool("healthcheck", false, "check a running core and exit")
	check := flag.Bool("check", false, "validate configuration without opening a database or listener")
	flag.Parse()

	// Show version and exit
	if *versionFlag {
		log.Printf("Nexus Hub Core %s", Version)
		log.Printf("Git Commit: %s", GitCommit)
		log.Printf("Build Date: %s", BuildDate)
		os.Exit(0)
	}

	path := os.Getenv("NEXUS_DB")
	if path == "" {
		path = "hub.db"
	}
	actions := 0
	for _, enabled := range []bool{*snapshot != "", *verify != "", *restore != "", *backup != "", *check, *probe} {
		if enabled {
			actions++
		}
	}
	if actions > 1 || (*restore != "") != (*into != "") || flag.NArg() != 0 {
		log.Fatal("use one operation at a time; -restore requires -into")
	}
	var maintenance error
	switch {
	case *snapshot != "":
		maintenance = db.Snapshot(path, *snapshot)
	case *verify != "":
		maintenance = db.VerifySnapshot(*verify)
	case *restore != "":
		maintenance = db.RestoreSnapshot(*restore, *into)
	case *backup != "":
		maintenance = db.Backup(path, *backup)
	}
	if maintenance != nil {
		log.Fatal(maintenance)
	}
	if *snapshot != "" || *verify != "" || *restore != "" || *backup != "" {
		log.Print("Storage operation completed")
		return
	}
	web.Version = Version
	key, addr, err := config()
	if err != nil {
		log.Fatal(err)
	}
	if *probe {
		if err = healthcheck(addr, key); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *check {
		log.Printf("Configuration valid. Core API %s, database %s", addr, path)
		return
	}
	if err = run(path, key, addr, *isDebug); err != nil {
		log.Fatal(err)
	}
}

func run(path, key, addr string, debug bool) error {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	unlock, err := db.LockInstance(path)
	if err != nil {
		return err
	}
	defer unlock()
	// 2. Initialize database (SQLite)
	database, err := db.NewDatabase(path)
	if err != nil {
		return err
	}

	defer database.Conn.Close()
	if err = os.MkdirAll("uploads/thumbnails", 0755); err != nil {
		return err
	}
	// 3. Create context for graceful shutdown
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// 4. Channels with pub-sub hub for broadcasting
	hub := api.NewHub()
	eventsDone := make(chan struct{})

	// 5. Worker for logging and distribution
	go func() {
		defer close(eventsDone)
		for packet := range hub.GetInternalChan() {
			// Save to database
			if err := database.SaveEvent(packet); err != nil {
				log.Printf("Failed to save event: %v", err)
			}
		}
	}()

	// 6. Start modules (Goroutines)
	if debug {
		go debugLogger(ctx, hub.Subscribe())
	}

	// Start printer status poller
	poller := printer.NewPoller(database, hub)
	pollCtx, stopPoller := context.WithCancel(context.Background())
	defer stopPoller()
	pollDone := make(chan struct{})
	go func() { defer close(pollDone); poller.Start(pollCtx) }()

	// Start job scheduler
	manager := dispatcher.New(ctx, database, hub)
	manager.UseSessions(poller)
	sched := scheduler.NewScheduler(database, hub, manager)
	schedDone := make(chan struct{})
	go func() { defer close(schedDone); sched.Start(ctx) }()

	err = web.Serve(ctx, listener, database, hub, manager, key)
	cancel()
	manager.Drain(10 * time.Second)
	stopPoller()
	<-pollDone
	<-schedDone
	hub.Close()
	<-eventsDone
	return err
}

func debugLogger(ctx context.Context, ch <-chan api.NexusPacket) {
	for {
		select {
		case <-ctx.Done():
			return
		case packet, ok := <-ch:
			if !ok {
				return
			}
			log.Printf("[DEBUG] Received packet: %s", packet.EventType)
		}
	}
}
