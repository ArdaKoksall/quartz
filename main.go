package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"quartz/internal/quartz"
)

func main() {
	if len(os.Args) != 2 || (os.Args[1] != "init" && os.Args[1] != "panel" && os.Args[1] != "generate") {
		fmt.Fprintln(os.Stderr, "Usage: quartz <init|panel|generate>")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	command := os.Args[1]
	var err error
	switch command {
	case "init":
		var database string
		database, err = quartz.Init(ctx)
		if err == nil {
			fmt.Printf("Initialized database %q.\n", database)
		}
	case "panel":
		err = quartz.Panel(ctx, os.Stdout)
	case "generate":
		var path string
		path, err = quartz.Generate()
		if err == nil {
			fmt.Printf("Generated Quartz client at %s.\n", path)
		}
	}
	stop()

	if err != nil {
		fmt.Fprintf(os.Stderr, "quartz %s: %v\n", command, err)
		os.Exit(1)
	}
}
