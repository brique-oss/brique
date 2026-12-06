/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package comm

import (
	"net"
	"strconv"
	"strings"

	"brique_engine/contracts/deployment"
	"brique_engine/engine/junction"
)

func allowedDeploymentListener(frame *junction.ContextRegistry, impl InterfaceImpl) bool {
	if frame == nil {
		return true
	}
	deploymentProfile, ok := frame.CtxCommReg.(interface{ DeploymentUsesProxy() bool })
	if !ok || !deploymentProfile.DeploymentUsesProxy() {
		return true
	}
	switch driver := impl.(type) {
	case *HttpInterface:
		return !driver.ingressEnabled || deploymentLoopback(driver.addr)
	case *HttpsInterface:
		return !driver.ingressEnabled || deploymentLoopback(driver.addr)
	default:
		return true
	}
}

func deploymentLoopback(address string) bool {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.ParseUint(port, 10, 16)
	return err == nil && portErr == nil && net.ParseIP(host).IsLoopback() && strconv.FormatUint(number, 10) != deployment.ProxyPort
}

// HasDeploymentHTTPSIngress checks the live root adapter selected for the proxy.
func (l *CommLoop) HasDeploymentHTTPSIngress(address, messagePath, browserOrigin string) bool {
	for _, runtime := range l.ifaces {
		if runtime.SignedExternalIngress == nil || !runtime.isRunning() {
			continue
		}
		driver, ok := runtime.Impl.(*HttpsInterface)
		if !ok || driver.listener == nil || driver.listener.Addr().String() != address || driver.path+"/msg" != messagePath {
			continue
		}
		if browserOrigin == "" {
			return true
		}
		browser := driver.browserWSS
		return browser.enabled && browser.endpointURL == "wss://"+strings.TrimPrefix(browserOrigin, "https://")+driver.path+"/ui" &&
			len(browser.uiOrigins) == 1 && browser.uiOrigins[0] == browserOrigin
	}
	return false
}
