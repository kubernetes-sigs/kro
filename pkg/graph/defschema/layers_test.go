// Copyright 2026 The Kubernetes Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package defschema

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLayers(t *testing.T) {
	defs := map[string]bool{"a": true, "b": true, "c": true, "d": true, "e": true}
	deps := map[string][]string{
		"b":   {"a"},
		"c":   {"a", "res"},
		"d":   {"b", "c"},
		"res": {"a"},
		"e":   {"res"},
	}
	order := []string{"a", "res", "b", "c", "e", "d"}
	got := Layers(order,
		func(id string) bool { return defs[id] },
		func(id string) []string { return deps[id] })
	assert.Equal(t, [][]string{{"a", "e"}, {"b", "c"}, {"d"}}, got)
}

func TestLayersNoDefs(t *testing.T) {
	got := Layers([]string{"x"}, func(string) bool { return false }, func(string) []string { return nil })
	assert.Empty(t, got)
}
