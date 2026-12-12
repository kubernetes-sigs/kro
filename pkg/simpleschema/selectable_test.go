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

package simpleschema

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildOpenAPISchemaSelectable(t *testing.T) {
	tests := []struct {
		name    string
		obj     map[string]any
		types   map[string]any
		want    []string
		wantErr string
	}{
		{
			name: "scalars and enums",
			obj: map[string]any{
				"environment": "string | default=\"dev\" selectable=true",
				"region":      "string | required=true enum=\"us,eu\" selectable=true",
				"replicas":    "integer | default=1 selectable=true",
				"enabled":     "boolean | selectable=true",
				"name":        "string | required=true",
			},
			want: []string{".enabled", ".environment", ".region", ".replicas"},
		},
		{
			name: "integer enum",
			obj: map[string]any{
				"level": "integer | enum=\"1,2,3\" selectable=true",
			},
			want: []string{".level"},
		},
		{
			name: "selectable=false is omitted",
			obj: map[string]any{
				"environment": "string | selectable=false",
				"region":      "string | selectable=true selectable=false",
			},
		},
		{
			name: "last selectable marker wins",
			obj: map[string]any{
				"environment": "string | selectable=false selectable=true",
			},
			want: []string{".environment"},
		},
		{
			name: "hyphenated field name",
			obj: map[string]any{
				"my-field": "string | selectable=true",
			},
			want: []string{".my-field"},
		},
		{
			name: "nested object",
			obj: map[string]any{
				"placement": map[string]any{
					"zone":   "string | selectable=true",
					"region": "string",
				},
				"environment": "string | selectable=true",
			},
			want: []string{".environment", ".placement.zone"},
		},
		{
			name: "type alias propagates and can be overridden",
			types: map[string]any{
				"Region": "string | enum=\"us,eu\" selectable=true",
			},
			obj: map[string]any{
				"region":  "Region",
				"primary": "Region | selectable=false",
			},
			want: []string{".region"},
		},
		{
			name: "struct custom type paths are prefixed at the use site",
			types: map[string]any{
				"Placement": map[string]any{
					"zone": "string | selectable=true",
					"name": "string",
				},
			},
			obj: map[string]any{
				"home": "Placement",
				"work": "Placement",
			},
			want: []string{".home.zone", ".work.zone"},
		},
		{
			name: "nested custom types",
			types: map[string]any{
				"City": "string | selectable=true",
				"Address": map[string]any{
					"city": "City",
					"zip":  "string | selectable=true",
				},
			},
			obj: map[string]any{
				"home": "Address",
			},
			want: []string{".home.city", ".home.zip"},
		},
		{
			name: "float is rejected",
			obj: map[string]any{
				"ratio": "float | selectable=true",
			},
			wantErr: "only valid for string, integer, and boolean",
		},
		{
			name: "object is rejected",
			obj: map[string]any{
				"meta": "object | selectable=true",
			},
			wantErr: "only valid for string, integer, and boolean",
		},
		{
			name: "array is rejected",
			obj: map[string]any{
				"tags": "[]string | selectable=true",
			},
			wantErr: "only valid for string, integer, and boolean",
		},
		{
			name: "map is rejected",
			obj: map[string]any{
				"labels": "map[string]string | selectable=true",
			},
			wantErr: "only valid for string, integer, and boolean",
		},
		{
			name: "invalid marker value",
			obj: map[string]any{
				"environment": "string | selectable=maybe",
			},
			wantErr: "failed to parse selectable marker value",
		},
		{
			name: "selectable field under an array is rejected",
			types: map[string]any{
				"Item": map[string]any{
					"name": "string | selectable=true",
				},
			},
			obj: map[string]any{
				"items": "[]Item",
			},
			wantErr: "cannot be nested under an array",
		},
		{
			name: "selectable type alias under an array is rejected",
			types: map[string]any{
				"Name": "string | selectable=true",
			},
			obj: map[string]any{
				"names": "[]Name",
			},
			wantErr: "cannot be nested under an array",
		},
		{
			name: "selectable field under a map is rejected",
			types: map[string]any{
				"Region": "string | selectable=true",
			},
			obj: map[string]any{
				"regions": "map[string]Region",
			},
			wantErr: "cannot be nested under a map",
		},
		{
			name: "dotted field name is rejected",
			obj: map[string]any{
				"a.b": "string | selectable=true",
			},
			wantErr: `field name "a.b" cannot be used in a selectable field JSONPath`,
		},
		{
			// CRD selectableFields JSONPath splits on "." and rejects bracket
			// notation, so a parent named "a.b" cannot be addressed. ".a.b.zone"
			// would be read as the fields a, b, zone.
			name: "selectable child under a dotted field name is rejected",
			obj: map[string]any{
				"a.b": map[string]any{
					"zone": "string | selectable=true",
				},
			},
			wantErr: `field name "a.b" cannot be used in a selectable field JSONPath`,
		},
		{
			name: "dotted field without a selectable descendant is allowed",
			obj: map[string]any{
				"a.b": map[string]any{
					"zone": "string",
				},
			},
		},
		{
			name: "nine fields are collected; the CRD layer enforces the limit",
			obj: map[string]any{
				"a": "string | selectable=true",
				"b": "string | selectable=true",
				"c": "string | selectable=true",
				"d": "string | selectable=true",
				"e": "string | selectable=true",
				"f": "string | selectable=true",
				"g": "string | selectable=true",
				"h": "string | selectable=true",
				"i": "string | selectable=true",
			},
			want: []string{".a", ".b", ".c", ".d", ".e", ".f", ".g", ".h", ".i"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			schema, paths, err := BuildOpenAPISchema(tt.obj, tt.types)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, schema)
			assert.Equal(t, tt.want, paths)
		})
	}
}

func TestSelectableDoesNotChangeOpenAPISchema(t *testing.T) {
	withMarker := map[string]any{
		"environment": "string | default=\"dev\" selectable=true",
		"replicas":    "integer | default=1",
	}
	withoutMarker := map[string]any{
		"environment": "string | default=\"dev\"",
		"replicas":    "integer | default=1",
	}

	marked, paths, err := BuildOpenAPISchema(withMarker, nil)
	require.NoError(t, err)
	plain, err := ToOpenAPISpec(withoutMarker, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{".environment"}, paths)
	assert.Equal(t, plain, marked)
}
