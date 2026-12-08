module github.com/kfet/zulip-acp

go 1.27.3

require (
	github.com/coder/acp-go-sdk v0.20.0
	github.com/coder/websocket v1.8.15
	github.com/kfet/acp-kit v0.54.2
	github.com/kfet/distkit v0.1.10
	github.com/kfet/zulip-seal v0.2.1
	golang.org/x/image v0.31.0
	golang.org/x/term v0.48.0
)

require (
	filippo.io/age v1.3.2 // indirect
	filippo.io/hpke v0.4.0 // indirect
	github.com/kfet/covgate v0.1.2 // indirect
	golang.org/x/crypto v0.59.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

tool github.com/kfet/covgate/cmd/covgate
