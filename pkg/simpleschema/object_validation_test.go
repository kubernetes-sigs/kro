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
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func TestApplyObjectMarkers(t *testing.T) {
	tests := []struct {
		name         string
		value        string
		wantRequired []string
		wantRules    []string
		wantDesc     string
		wantErr      string
	}{
		{name: "required", value: "required=true", wantRequired: []string{"spec"}},
		{name: "not required", value: "required=false"},
		{
			name:         "required with a rule",
			value:        `required=true validation="!has(self.foo) || self.bar == 'baz'"`,
			wantRequired: []string{"spec"},
			wantRules:    []string{"!has(self.foo) || self.bar == 'baz'"},
		},
		{name: "immutable", value: "immutable=true", wantRules: []string{"self == oldSelf"}},
		{name: "description", value: `description="Application settings"`, wantDesc: "Application settings"},
		{name: "rejects a type declaration", value: "object | required=true", wantErr: "invalid marker key"},
		{name: "rejects defaults", value: "default={}", wantErr: "not supported"},
		{name: "rejects string markers", value: "maxLength=3", wantErr: "not supported"},
		{name: "rejects malformed required", value: "required=maybe", wantErr: "failed to parse required"},
		{name: "rejects an empty rule", value: `validation=""`, wantErr: "validation failed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := &extv1.JSONSchemaProps{Type: "object"}
			schema := &extv1.JSONSchemaProps{Type: "object"}
			err := ApplyObjectMarkers(tt.value, "spec", schema, parent)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantRequired, parent.Required)
			var rules []string
			for _, rule := range schema.XValidations {
				rules = append(rules, rule.Rule)
			}
			assert.Equal(t, tt.wantRules, rules)
			assert.Equal(t, tt.wantDesc, schema.Description)
		})
	}
}

func TestApplyObjectMarkersDefault(t *testing.T) {
	tests := []struct {
		name        string
		value       string
		wantDefault bool
	}{
		{name: "required drops the default", value: "required=true"},
		{name: "not required keeps the default", value: "required=false", wantDefault: true},
		{name: "other markers keep the default", value: `description="settings"`, wantDefault: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := &extv1.JSONSchemaProps{Type: "object"}
			// The default kro sets on spec when all its fields are optional and
			// some of them have defaults.
			schema := &extv1.JSONSchemaProps{Type: "object", Default: &extv1.JSON{Raw: []byte("{}")}}
			require.NoError(t, ApplyObjectMarkers(tt.value, "spec", schema, parent))
			if tt.wantDefault {
				assert.NotNil(t, schema.Default)
			} else {
				assert.Nil(t, schema.Default)
			}
		})
	}
}
