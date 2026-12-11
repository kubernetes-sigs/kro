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

package graph

import (
	"github.com/google/cel-go/cel"
	celast "github.com/google/cel-go/common/ast"
)

// The build context holds the checked ASTs for templates, forEach, includeWhen,
// readyWhen, projected instance status and author conditions. Scan them once
// for this revision. An indirect read (such as passing the whole child to a
// function) may observe status, so only positively identified paths are safe.
func markStatusIndependentNodes(nodes map[string]*Node, expressions map[checkedASTKey]*cel.Ast) {
	for _, node := range nodes {
		node.Meta.StatusIndependent = node.Meta.Type == NodeTypeResource
	}
	for _, expression := range expressions {
		root := celast.NavigateAST(expression.NativeRep())
		for _, id := range celast.MatchDescendants(root, celast.KindMatcher(celast.IdentKind)) {
			node := nodes[id.AsIdent()]
			if node != nil && node.Meta.StatusIndependent && !statusIndependentRead(id) {
				node.Meta.StatusIndependent = false
			}
		}
	}
}

func statusIndependentRead(id celast.NavigableExpr) bool {
	parent, ok := id.Parent()
	if !ok || parent.Kind() != celast.SelectKind {
		return false
	}
	field := parent.AsSelect()
	switch field.FieldName() {
	case "spec", "apiVersion", "kind":
		return true
	case "metadata":
		if field.IsTestOnly() {
			return true // has(child.metadata)
		}
		next, ok := parent.Parent()
		if ok && next.Kind() == celast.SelectKind {
			switch next.AsSelect().FieldName() {
			case "name", "namespace", "uid", "generation", "labels", "annotations",
				"ownerReferences", "finalizers", "creationTimestamp", "deletionTimestamp",
				"deletionGracePeriodSeconds", "generateName":
				return true
			}
		}
	}
	return false
}
