/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Remove from server leaves nothing of the deployment in the server's Docker but its images: the Compose network of
// its project goes with its containers.
func TestRemoveFromServerAlsoRemovesTheComposeNetwork(t *testing.T) {
	bin := t.TempDir()
	record := filepath.Join(bin, "docker.log")
	fakes := map[string]string{
		// Answers as Docker would for a project with one container and one network, and records what is asked.
		"docker": "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + shellArgument(record) + "\n" +
			"case \"$1 $2\" in 'ps -aq') echo c1;; 'network ls') echo n1;; esac\n",
	}
	if _, err := exec.LookPath("flock"); err != nil {
		fakes["flock"] = "#!/bin/sh\nexit 0\n"
	}
	for name, content := range fakes {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	directory := filepath.Join(retentionDirectory(t), "demo")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "deployment.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "admin"), []byte("#!/bin/sh\nexport BRIQUE_PROJECT='demo-1234'\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("sh", "-c", deploymentSSHCommand(removeRemoteDeployment, directory, "")).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(raw)
	for _, want := range []string{
		"ps -aq --filter label=com.docker.compose.project=demo-1234\n",
		"rm -f c1\n",
		"network ls -q --filter label=com.docker.compose.project=demo-1234\n",
		"network rm n1\n",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("docker was not asked %q; it was asked:\n%s", want, calls)
		}
	}
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Fatalf("the deployment directory is still there: %v", err)
	}
}
