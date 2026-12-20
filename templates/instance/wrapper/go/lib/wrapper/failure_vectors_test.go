// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package wrapper

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The shared corpus of parameter failures (wrapper/vectors/failures.json): this runtime must agree with the Python, C++ and
// Rust ones.

type failureCase struct {
	Name   string                       `json:"name"`
	Create map[string]map[string]string `json:"create"`
	Link   map[string]string            `json:"link"`
	Ref    map[string]any               `json:"ref"`
	Expect *struct {
		Code   string `json:"code"`
		Reason string `json:"reason"`
	} `json:"expect"`
	Value  json.RawMessage `json:"value"`
	Kept   []string        `json:"kept"`
	Params map[string]any  `json:"params"`
	Get    string          `json:"get"`
}

type failureCorpus struct {
	Wrapper   string        `json:"wrapper"`
	Object    []failureCase `json:"object"`
	File      []failureCase `json:"file"`
	Parameter []failureCase `json:"parameter"`
}

func loadFailureCorpus(t *testing.T) failureCorpus {
	t.Helper()
	path := os.Getenv("BRIQUE_FAILURE_VECTORS")
	if path == "" {
		path = filepath.Join("..", "..", "..", "vectors", "failures.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var corpus failureCorpus
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	return corpus
}

// failureInstance is a fresh instance whose boundary context is /root (a canonical directory), and a directory outside it.
func failureInstance(t *testing.T, wrapperName string) (*Runtime, func(string) string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "context.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BRIQUE_CTX_DIR", root)
	t.Setenv("BRIQUE_CTX_ID", "/root")
	t.Setenv("BRIQUE_WRAPPER_NAME", wrapperName)
	r := NewRuntime()
	r.registry = NewRegistry()
	service, err := NewTransitService(r)
	if err != nil {
		t.Fatal(err)
	}
	r.transit = service
	transitDir := filepath.Join(root, "tmp", "wrapper_"+wrapperName, "transit")
	expand := func(template string) string {
		return strings.NewReplacer("{transit}", transitDir, "{root}", root, "{outside}", outside).Replace(template)
	}
	return r, expand
}

func prepareFailureCase(t *testing.T, c failureCase, expand func(string) string) {
	t.Helper()
	for template, content := range c.Create {
		path := expand(template)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		data := []byte(content["text"])
		if encoded, ok := content["hex"]; ok {
			decoded, err := hex.DecodeString(strings.ReplaceAll(encoded, " ", ""))
			if err != nil {
				t.Fatal(err)
			}
			data = decoded
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for template, pointed := range c.Link {
		link := expand(template)
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(expand(pointed), link); err != nil {
			t.Fatal(err)
		}
	}
}

func checkFailure(t *testing.T, name string, err error, code, reason string) {
	t.Helper()
	var transit *TransitError
	if !errors.As(err, &transit) {
		t.Fatalf("%s: want a typed transit error, got %T %v", name, err, err)
	}
	if transit.Reason != reason || transit.Code() != code {
		t.Fatalf("%s: got %s/%s, want %s/%s (%v)", name, transit.Code(), transit.Reason, code, reason, err)
	}
}

func TestFailureVectorsReferences(t *testing.T) {
	corpus := loadFailureCorpus(t)
	for _, c := range append(append([]failureCase{}, corpus.Object...), corpus.File...) {
		t.Run(c.Name, func(t *testing.T) {
			r, expand := failureInstance(t, corpus.Wrapper)
			prepareFailureCase(t, c, expand)
			ref := map[string]any{}
			for key, value := range c.Ref {
				if text, ok := value.(string); ok {
					value = expand(text)
				}
				ref[key] = value
			}
			value, err := r.transit.resolve(ref, nil)
			if c.Value != nil {
				if err != nil {
					t.Fatalf("%s: %v", c.Name, err)
				}
				var want any
				_ = json.Unmarshal(c.Value, &want)
				if !reflect.DeepEqual(value, want) {
					t.Fatalf("%s: got %#v, want %#v", c.Name, value, want)
				}
				if _, statErr := os.Lstat(ref["@file"].(string)); !os.IsNotExist(statErr) {
					t.Fatalf("%s: the file read is not deleted", c.Name)
				}
			} else {
				checkFailure(t, c.Name, err, c.Expect.Code, c.Expect.Reason)
			}
			if len(c.Kept) > 0 {
				_ = r.transit.release(ref, nil, true) // a received parameter the capacity did not read
			}
			for _, kept := range c.Kept {
				if _, err := os.Lstat(expand(kept)); err != nil {
					t.Fatalf("%s: %s is not kept: %v", c.Name, kept, err)
				}
			}
		})
	}
}

func TestFailureVectorsParameters(t *testing.T) {
	corpus := loadFailureCorpus(t)
	for _, c := range corpus.Parameter {
		t.Run(c.Name, func(t *testing.T) {
			r, _ := failureInstance(t, corpus.Wrapper)
			_, err := newParams(c.Params, r, nil).Value(c.Get)
			checkFailure(t, c.Name, err, c.Expect.Code, c.Expect.Reason)
		})
	}
}
