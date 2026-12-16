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

// Layers groups the def IDs in order into layers. A def's layer is 0 when it
// reads no other def, and otherwise one more than the highest layer among the
// defs it reads. Defs in one layer never read each other, so a typed CEL
// environment built from the schemas of all earlier layers can compile every
// def in the layer.
//
// order must be topologically sorted. deps returns the IDs a node reads.
// Dependencies on non-def nodes are ignored because their schemas are known
// before any def is typed. Layers keeps the relative order of order within a
// layer.
func Layers(order []string, isDef func(id string) bool, deps func(id string) []string) [][]string {
	level := make(map[string]int, len(order))
	var layers [][]string
	for _, id := range order {
		if !isDef(id) {
			continue
		}
		l := 0
		for _, d := range deps(id) {
			if dl, ok := level[d]; ok && dl+1 > l {
				l = dl + 1
			}
		}
		level[id] = l
		for len(layers) <= l {
			layers = append(layers, nil)
		}
		layers[l] = append(layers[l], id)
	}
	return layers
}
