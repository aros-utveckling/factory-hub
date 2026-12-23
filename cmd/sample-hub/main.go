// Command sample-hub starts the hub on sample data with a stand-in sign-in,
// for tests and reviews only. It is not part of the released hub.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/aros-utveckling/factory-hub/internal/samplehub"
)

func main() {
	addr := flag.String("addr", samplehub.DefaultAddr, "loopback address to listen on")
	flag.Parse()
	h, err := samplehub.Start(*addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sample-hub:", err)
		os.Exit(1)
	}
	fmt.Println(h.ReadyLine())
	done := make(chan os.Signal, 1)
	signal.Notify(done, syscall.SIGINT, syscall.SIGTERM)
	<-done
	if err := h.Close(); err != nil {
		log.Fatalf("sample-hub: %v", err)
	}
}
