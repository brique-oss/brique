//go:build brique_contract_test

package gateway

import "os"

// Contract-validation fault injection is absent from nominal builds. It lets
// the language-agnostic Capacity suite observe recovery from a panic at the
// exact boundary that production code protects.
func init() {
	if os.Getenv("BRIQUE_CONTRACT_FAULT") == "panic_after_transmitting" {
		testHookTransmitting = func() { panic("contract fault after transmitting") }
	}
}
