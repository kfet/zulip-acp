module github.com/kfet/zulip-acp

go 1.27.3

require (
	github.com/coder/acp-go-sdk v0.20.0
	github.com/coder/websocket v1.8.15
	github.com/kfet/acp-kit v0.55.0
	github.com/kfet/distkit v0.1.10
	github.com/kfet/zulip-seal v0.3.0
	golang.org/x/image v0.31.0
	golang.org/x/term v0.48.0
)

require (
	github.com/google/go-tpm v0.9.8 // indirect
	github.com/kfet/covgate v0.1.2 // indirect
	golang.org/x/crypto v0.59.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

tool github.com/kfet/covgate/cmd/covgate
