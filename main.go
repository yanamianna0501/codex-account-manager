package main

import (
	"embed"
	"github.com/yanamianna0501/codex-account-manager/internal/app"
	"os"
)

//go:embed static
var static embed.FS

var version = "v2.0.0-dev"

func main() { os.Exit(app.Run(os.Args[1:], static, version)) }
