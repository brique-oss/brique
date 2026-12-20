// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package wrapper

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The shared corpus of single values at the inline limit (wrapper/vectors/transit_values.json): this runtime must agree with the
// Python, C++ and Rust ones.

type valueSpec struct {
	Repeat string `json:"repeat"`
	Times  int    `json:"times"`
}

func TestTransitValueVectors(t *testing.T) {
	path := os.Getenv("BRIQUE_TRANSIT_VALUE_VECTORS")
	if path == "" {
		path = filepath.Join("..", "..", "..", "vectors", "transit_values.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Limit int `json:"inline_limit_bytes"`
		Cases []struct {
			Name  string               `json:"name"`
			Value map[string]valueSpec `json:"value"`
			Form  string               `json:"form"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	if corpus.Limit != transitInlineLimit {
		t.Fatalf("the corpus limit %d is not this runtime's", corpus.Limit)
	}
	r := testTransitRuntime(t)
	instance := Address{Context: "child", Cap: "elsewhere", Type: TypeUser} // a capacity of another wrapper of the instance
	for _, c := range corpus.Cases {
		var value any
		if spec, ok := c.Value["text"]; ok {
			value = strings.Repeat(spec.Repeat, spec.Times)
		} else {
			spec := c.Value["object"]
			value = map[string]any{"t": strings.Repeat(spec.Repeat, spec.Times)}
		}
		out, err := r.transit.Emit(value, instance, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		form := "inline"
		if ref, ok := out.(map[string]any); ok && isTransitRef(ref) {
			form = "other reference"
			if _, isFile := ref["@file"]; isFile {
				form = "file"
			}
		}
		if form != c.Form {
			t.Fatalf("%s: %s, want %s", c.Name, form, c.Form)
		}
		if form == "file" {
			back, err := r.transit.resolve(out, nil)
			if err != nil {
				t.Fatalf("%s: %v", c.Name, err)
			}
			if !reflect.DeepEqual(back, value) {
				t.Fatalf("%s: the file does not hold the value", c.Name)
			}
		}
	}
}
