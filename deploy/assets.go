/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package deploy

import "embed"

// Files are the recipes installed alongside a Launcher-managed deployment.
//
//go:embed Dockerfile Dockerfile.git-admin prepared-entrypoint.sh brique-admin brique-maintenance.sh brique-git.sh compose*.yaml
var Files embed.FS
