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

package hash

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubernetes-sigs/kro/api/v1alpha1"
)

func versionedSpec(previous ...v1alpha1.PreviousSchemaVersion) v1alpha1.ResourceGraphDefinitionSpec {
	return v1alpha1.ResourceGraphDefinitionSpec{
		Schema: &v1alpha1.Schema{
			Kind:             "App",
			APIVersion:       "v1beta1",
			Group:            "kro.run",
			Spec:             raw(`{"name":"string"}`),
			PreviousVersions: previous,
		},
		Resources: []*v1alpha1.Resource{
			{ID: "config", Template: raw(`{"apiVersion":"v1","kind":"ConfigMap"}`)},
		},
	}
}

func TestSpecIgnoresRollout(t *testing.T) {
	base := versionedSpec()
	baseHash, err := Spec(base)
	require.NoError(t, err)

	for _, strategy := range []v1alpha1.RolloutStrategy{
		v1alpha1.RolloutStrategyLatest,
		v1alpha1.RolloutStrategyManual,
		"",
	} {
		withRollout := versionedSpec()
		withRollout.Rollout = &v1alpha1.Rollout{Strategy: strategy}

		got, err := Spec(withRollout)
		require.NoError(t, err)
		assert.Equal(t, baseHash, got, "rollout strategy %q must not affect the spec hash", strategy)
	}
}

func TestSpecTracksPreviousVersions(t *testing.T) {
	spoke := func(spec string) v1alpha1.PreviousSchemaVersion {
		return v1alpha1.PreviousSchemaVersion{APIVersion: "v1alpha1", Spec: raw(spec)}
	}

	withSpoke := versionedSpec(spoke(`{"name":"string"}`))
	assertDifferentHashes(t, versionedSpec(), withSpoke)

	// The spoke payload is normalized, so key order alone is not a change...
	reordered := versionedSpec(spoke(`{"name":"string","size":"integer"}`))
	assertSameHash(t, reordered, versionedSpec(spoke(`{"size":"integer","name":"string"}`)))

	// ... but an actual edit to a spoke is.
	assertDifferentHashes(t, withSpoke, reordered)

	deprecated := spoke(`{"name":"string"}`)
	deprecated.Deprecated = true
	assertDifferentHashes(t, withSpoke, versionedSpec(deprecated))
}
