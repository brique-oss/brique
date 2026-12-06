/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"errors"
	"fmt"
	"os"

	"brique_engine/engine/localruntime"
	securitycatalog "brique_engine/engine/security/catalog"
	securitymanager "brique_engine/engine/security/manager"
)

func installPreparedSecurityControl(control *localruntime.ControlServer, manager *securitymanager.Manager, root string) {
	control.SetSecurityControl(func(activate bool) (localruntime.SecurityStatus, error) {
		if activate {
			catalog, err := securitycatalog.Build(root)
			if err == nil {
				err = manager.Reload(catalog)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "Security reload rejected: %s\n", err)
				if errors.Is(err, securitymanager.ErrPublication) {
					control.RequestStop()
				}
				return localruntime.SecurityStatus{}, err
			}
		}
		runtime := manager.Runtime()
		return localruntime.SecurityStatus{
			Generation: runtime.Signers().Generation(),
			PolicyHash: runtime.Trust().Active().PolicyHash(),
			KeyID:      runtime.Signers().Active().Descriptor().KeyID,
		}, nil
	})
}
