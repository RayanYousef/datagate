//go:build !windows

package main

import (
	"fmt"
	"os"
)

func openAppWindow(url string) error {
	fmt.Printf("Open %s in a browser.\n", url)
	return nil
}

func showMessage(title, text string) { fmt.Fprintf(os.Stderr, "%s: %s\n", title, text) }
