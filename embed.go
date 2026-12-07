package noder

import "embed"

//go:embed all:static
var StaticFS embed.FS

//go:embed templates/sing-launcher/launch.ps1
var SingLauncherPS1 string

//go:embed templates/sing-launcher/start.bat
var SingLauncherBat string
