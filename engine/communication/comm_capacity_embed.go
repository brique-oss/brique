/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package comm

import "embed"

// CapacityFS holds the native Communication capacity descriptors.
//
//go:embed capacity/*.json
var CapacityFS embed.FS
