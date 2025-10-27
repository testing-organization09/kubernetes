/*
Copyright 2025 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package httputil

import (
	"fmt"
	"net/http"

	"github.com/munnerz/goautoneg"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// StatuszEndpointRestrictions implements content negotiation restrictions for the z-pages.
// It is used to validate and restrict which GroupVersionKinds are allowed for structured responses.
type StatuszEndpointRestrictions struct{}

// AllowsMediaTypeTransform checks if the provided GVK is supported for structured z-page responses.
func (StatuszEndpointRestrictions) AllowsMediaTypeTransform(mimeType string, mimeSubType string, gvk *schema.GroupVersionKind) bool {
	return isStructured(gvk)
}

func isStructured(gvk *schema.GroupVersionKind) bool {
	if gvk != nil {
		if gvk.Group == "config.k8s.io" && gvk.Version == "v1alpha1" {
			// TODO: extend this to Flagz once we have a structured Flagz type.
			if gvk.Kind == "Statusz" {
				return true
			}
		}
	}

	return false
}

func NegotiateMediaType(r *http.Request, serializer runtime.NegotiatedSerializer, restrictions StatuszEndpointRestrictions) (runtime.SerializerInfo, *schema.GroupVersionKind, error) {
	accepted := serializer.SupportedMediaTypes()
	header := r.Header.Get("Accept")

	clauses := goautoneg.ParseAccept(header)
	for _, clause := range clauses {
		mediaType := clause.Type + "/" + clause.SubType
		for _, info := range accepted {
			if info.MediaType == mediaType {
				convertGVK := extractGVK(clause.Params)
				if restrictions.AllowsMediaTypeTransform(info.MediaType, "", convertGVK) {
					return info, convertGVK, nil
				}

				// Invalid clause (e.g., missing g/v/as or wrong GVK).
				break
			}
		}
	}

	return runtime.SerializerInfo{}, nil, fmt.Errorf("no acceptable media type found or all clauses missing required g, v, as params")
}

func extractGVK(params map[string]string) *schema.GroupVersionKind {
	if params["as"] != "" || params["g"] != "" || params["v"] != "" {
		return &schema.GroupVersionKind{
			Kind:    params["as"],
			Group:   params["g"],
			Version: params["v"],
		}
	}
	return nil
}
