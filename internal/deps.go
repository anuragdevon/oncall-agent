//go:build deps

// Package internal pins modules before the packages that use them exist.
package internal

import (
	_ "github.com/go-logfmt/logfmt"
	_ "github.com/modelcontextprotocol/go-sdk/mcp"
	_ "modernc.org/sqlite"
)
