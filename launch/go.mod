module github.com/jasonrdsouza/gantry/launch

go 1.27

require (
	github.com/BurntSushi/toml v1.6.0
	golang.org/x/crypto v0.61.0
)

require (
	github.com/evanw/esbuild v0.28.2 // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/telemetry v0.0.0-20261209163622-71384a4e5764 // indirect
	golang.org/x/tools v0.54.0 // indirect
	golang.org/x/vuln v1.11.0 // indirect
)

tool (
	github.com/evanw/esbuild/cmd/esbuild
	golang.org/x/vuln/cmd/govulncheck
)
