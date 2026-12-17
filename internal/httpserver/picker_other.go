//go:build !windows

package httpserver

import "context"

func pickFolder(context.Context, string) (string, error) { return "", errNoPicker }
