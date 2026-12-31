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

package generate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

func TestCRDManifestIsApplicable(t *testing.T) {
	crd := &extv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "webapps.kro.run"},
		Spec: extv1.CustomResourceDefinitionSpec{
			Group: "kro.run",
			Names: extv1.CustomResourceDefinitionNames{Plural: "webapps", Kind: "WebApp"},
			Scope: extv1.NamespaceScoped,
		},
	}

	for _, format := range []string{"yaml", "json"} {
		t.Run(format, func(t *testing.T) {
			manifest, err := crdManifest(crd)
			require.NoError(t, err)
			b, err := marshalObject(manifest, format)
			require.NoError(t, err)

			var got map[string]interface{}
			require.NoError(t, yaml.Unmarshal(b, &got))
			assert.Equal(t, "apiextensions.k8s.io/v1", got["apiVersion"])
			assert.Equal(t, "CustomResourceDefinition", got["kind"])
			assert.NotContains(t, got, "typemeta")
			assert.NotContains(t, got, "objectmeta")
			assert.NotContains(t, got, "status")

			var decoded extv1.CustomResourceDefinition
			require.NoError(t, yaml.UnmarshalStrict(b, &decoded))
			assert.Equal(t, "webapps.kro.run", decoded.Name)
			assert.Equal(t, "WebApp", decoded.Spec.Names.Kind)
		})
	}
	assert.Empty(t, crd.Kind, "crdManifest must not mutate its input")
}

func TestMarshalObjectUnstructuredYAML(t *testing.T) {
	obj := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "kro.run/v1alpha1",
		"kind":       "WebApp",
		"metadata":   map[string]interface{}{"name": "webapp-sample"},
	}}

	b, err := marshalObject(obj, "yaml")
	require.NoError(t, err)

	var got map[string]interface{}
	require.NoError(t, yaml.Unmarshal(b, &got))
	assert.NotContains(t, got, "object")
	assert.Equal(t, "WebApp", got["kind"])
}
