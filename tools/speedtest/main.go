//go:build unix

// Command speedtest compares how fast PeerDrop and LocalSend transfer the
// same files between two computers, without anyone clicking.
//
// On the receiving computer:  go run ./tools/speedtest receive
// On the sending computer:    go run ./tools/speedtest send -to <its IP address>
//
// Both apps are measured in the same way, by the receiving computer: from the
// moment the first file appears in the download folder until the app reports
// that everything was received. Finding the device, connecting and accepting
// are left out. Every received file is compared with the original.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
)

const (
	controlPort = 53400 // the two halves of this program talk here
	// localSendPort is fixed: the LocalSend CLI looks for an IP address on it.
	localSendPort = 53317
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if len(os.Args) < 2 {
		usage()
	}
	slog.SetLogLoggerLevel(slog.LevelWarn) // not every connection
	var err error
	switch args := os.Args[2:]; os.Args[1] {
	case "receive":
		f := flag.NewFlagSet("receive", flag.ExitOnError)
		cli := f.String("localsend", "localsend-cli", "the LocalSend CLI")
		dir := f.String("dir", "", "where to receive files (default: a temporary folder)")
		_ = f.Parse(args)
		err = receive(ctx, *cli, *dir)
	case "send":
		f := flag.NewFlagSet("send", flag.ExitOnError)
		var o options
		f.StringVar(&o.to, "to", "", "IP address of the receiving computer")
		f.StringVar(&o.cli, "localsend", "localsend-cli", "the LocalSend CLI")
		f.IntVar(&o.runs, "runs", 5, "how often each app sends each test")
		f.IntVar(&o.sizeMB, "size", 1024, "size of the big file in MB")
		f.IntVar(&o.files, "files", 1000, "number of small files (4 KB each)")
		f.StringVar(&o.out, "out", "speedtest.csv", "where to save every single run")
		_ = f.Parse(args)
		if o.to == "" || o.runs < 1 || o.sizeMB < 1 || o.files < 1 {
			f.Usage()
			os.Exit(2)
		}
		err = send(ctx, o)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "speedtest:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: speedtest receive\n       speedtest send -to <IP address of the receiving computer>")
	os.Exit(2)
}
