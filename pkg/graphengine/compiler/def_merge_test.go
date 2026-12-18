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

package compiler

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	expv1alpha1 "github.com/kubernetes-sigs/kro/api/v1alpha1"
)

// TestDefNodeMapFieldMergeCompiles verifies that map.merge() type-checks when
// invoked on a homogeneous map field defined in a Graph def node, while
// preserving field access and top-level def schema typing.
func TestDefNodeMapFieldMergeCompiles(t *testing.T) {
	t.Parallel()
	g := &expv1alpha1.Graph{
		ObjectMeta: metav1.ObjectMeta{Name: "vpc-dev-b"},
		Spec: expv1alpha1.GraphSpec{
			Nodes: []expv1alpha1.Node{
				{
					ID: "meta",
					Def: rawExtensionFromObject(map[string]any{
						"commonLabels": map[string]any{"owner": "mine"},
						"commonTags":   map[string]any{"Owner": "mine", "VPCName": "vpc-dev-b"},
						"name":         "vpc-dev-b",
					}),
				},
				{
					ID: "configmap",
					Template: rawExtensionFromObject(map[string]any{
						"apiVersion": "v1",
						"kind":       "ConfigMap",
						"metadata": map[string]any{
							"name":   "${meta.name}",
							"labels": "${meta.commonLabels}",
						},
						"data": map[string]any{
							"owner": "${meta.commonTags.Owner}",
							"tags1": `${json.encode({"Owner": "mine"}.merge({"Name": meta.name}))}`,
							"tags2": `${json.encode(meta.commonTags.merge({"Name": meta.name}))}`,
						},
					}),
				},
			},
		},
	}
	_, err := newTestCompiler(t).Compile(g)
	require.NoError(t, err)
}
