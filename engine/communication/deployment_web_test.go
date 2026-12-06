package comm

import "testing"

func TestDeploymentListenerRemainsOnLoopbackOutsideProxyPort(t *testing.T) {
	for _, address := range []string{"0.0.0.0:18443", ":8443", "127.0.0.1:8443", "[::1]:08443", "127.0.0.1:https-alt"} {
		if deploymentLoopback(address) {
			t.Errorf("accepted deployment listener %q", address)
		}
	}
	for _, address := range []string{"127.0.0.1:18443", "[::1]:0"} {
		if !deploymentLoopback(address) {
			t.Errorf("rejected private deployment listener %q", address)
		}
	}
}
