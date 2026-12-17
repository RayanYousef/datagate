package main

import (
	"flag"
	"fmt"
	"net"
	"time"

	"github.com/RayanYousef/datagate/internal/httpserver"
)

// openSettings opens the settings page in its own app window. It does not
// start the server: the page needs the server that start.cmd runs.
func openSettings(args []string) error {
	fs := flag.NewFlagSet("settings", flag.ContinueOnError)
	addr := fs.String("settings-addr", "127.0.0.1:8091", "address of the settings page")
	wait := fs.Duration("wait", 15*time.Second, "how long to wait for the server to start")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := httpserver.RequireLoopback(*addr); err != nil {
		return err
	}
	if !waitForServer(*addr, *wait) {
		msg := fmt.Sprintf("The server is not running, so the settings cannot open.\n\nStart it with start.cmd, then try again.\n\n(Nothing answers at %s.)", *addr)
		showMessage("DataGate", msg)
		return fmt.Errorf("nothing answers at %s", *addr)
	}
	return openAppWindow("http://" + *addr + "/")
}

// waitForServer reports whether something accepts connections at addr
// within d.
func waitForServer(addr string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			c.Close()
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(300 * time.Millisecond)
	}
}
