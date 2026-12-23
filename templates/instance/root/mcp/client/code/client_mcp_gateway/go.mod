module client_mcp_gateway

go 1.25.0

require (
	brique/wrapper v0.0.0
	github.com/google/jsonschema-go v0.4.4
	github.com/modelcontextprotocol/go-sdk v1.9.1
	golang.org/x/oauth2 v0.36.0
)

require (
	github.com/golang-jwt/jwt/v5 v5.4.0 // indirect
	github.com/segmentio/asm v1.2.1 // indirect
	github.com/segmentio/encoding v0.5.4 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	golang.org/x/net v0.58.0 // indirect
	golang.org/x/sync v0.22.0 // indirect
	golang.org/x/sys v0.47.0 // indirect
	golang.org/x/time v0.15.0 // indirect
	golang.org/x/tools v0.49.0 // indirect
)

// The generic runtime shared by every Go wrapper of the instance: <instance>/wrapper/go/lib.
replace brique/wrapper => ../../../../../wrapper/go/lib
