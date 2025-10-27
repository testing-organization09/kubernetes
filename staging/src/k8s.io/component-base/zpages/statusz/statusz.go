/*
Copyright 2024 The Kubernetes Authors.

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

package statusz

import (
	"bytes"
	"fmt"
	"html"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/munnerz/goautoneg"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/component-base/compatibility"
	"k8s.io/component-base/zpages/httputil"
	"k8s.io/klog/v2"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	v1alpha1 "k8s.io/component-base/zpages/statusz/api/v1alpha1"
)

var (
	delimiters            = []string{":", ": ", "=", " "}
	nonDebuggingEndpoints = map[string]bool{
		"/apis":        true,
		"/api":         true,
		"/openid":      true,
		"/openapi":     true,
		"/.well-known": true,
	}
	supportedMediaTypes = []string{
		"text/plain",
		"application/json",
	}
)

const (
	DefaultStatuszPath = "/statusz"
	Kind               = "Statusz"
	GroupName          = "config.k8s.io"
	Version            = "v1alpha1"
)

const headerFmt = `
%s statusz
Warning: This endpoint is not meant to be machine parseable, has no formatting compatibility guarantees and is for debugging purposes only.
`

type mux interface {
	Handle(path string, handler http.Handler)
}

type ListedPathsOption []string

func NewRegistry(effectiveVersion compatibility.EffectiveVersion, opts ...Option) statuszRegistry {
	r := &registry{
		effectiveVersion: effectiveVersion,
	}
	for _, opt := range opts {
		opt(r)
	}

	return r
}

func Install(m mux, componentName string, reg statuszRegistry) {
	scheme := runtime.NewScheme()
	v1alpha1.AddToScheme(scheme)
	serializer := serializer.NewCodecFactory(scheme)
	m.Handle(DefaultStatuszPath, handleStatusz(componentName, reg, serializer, httputil.StatuszEndpointRestrictions{}))
}

func handleStatusz(componentName string, reg statuszRegistry, serializer runtime.NegotiatedSerializer, restrictions httputil.StatuszEndpointRestrictions) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		accept := r.Header.Get("Accept")
		if accept == "" || accept == "*/*" {
			writePlainTextResponse(componentName, reg, w)
			return
		}

		chosenMediaType := goautoneg.Negotiate(accept, supportedMediaTypes)
		switch chosenMediaType {

		case "text/plain":
			writePlainTextResponse(componentName, reg, w)

		case "application/json":
			serializerInfo, gvk, err := httputil.NegotiateMediaType(r, serializer, restrictions)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotAcceptable)
				return
			}
			writeJSONResponse(componentName, reg, serializerInfo, gvk, w, r)
		default:
			msg := "not acceptable: supported media types are: " +
				`application/json;as=Statusz;g=config.k8s.io;v=v1alpha1, ` +
				`text/plain`
			http.Error(w, msg, http.StatusNotAcceptable)
		}
	}
}

func writePlainTextResponse(componentName string, reg statuszRegistry, w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if _, err := fmt.Fprintf(w, headerFmt, componentName); err != nil {
		klog.Errorf("error while writing statusz header: %v", err)
	}

	randomIndex := rand.Intn(len(delimiters))
	delim := html.EscapeString(delimiters[randomIndex])
	startTime := html.EscapeString(reg.processStartTime().Format(time.UnixDate))
	uptime := html.EscapeString(uptime(reg.processStartTime()))
	goVersion := html.EscapeString(reg.goVersion())
	binaryVersion := html.EscapeString(reg.binaryVersion().String())

	var emulationVersion string
	if reg.emulationVersion() != nil {
		emulationVersion = fmt.Sprintf(`Emulation version%s %s`, delim, html.EscapeString(reg.emulationVersion().String()))
	}

	paths := strings.Join(aggregatePaths(reg.paths()), " ")
	if paths != "" {
		paths = fmt.Sprintf(`Paths%s %s`, delim, html.EscapeString(paths))
	}

	status := fmt.Sprintf(`
Started%[1]s %[2]s
Up%[1]s %[3]s
Go version%[1]s %[4]s
Binary version%[1]s %[5]s
%[6]s
%[7]s
`, delim, startTime, uptime, goVersion, binaryVersion, emulationVersion, paths)
	if _, err := fmt.Fprint(w, status); err != nil {
		klog.Errorf("error while writing statusz body: %v", err)
	}
}

func writeJSONResponse(componentName string, reg statuszRegistry, serializerInfo runtime.SerializerInfo, gvk *schema.GroupVersionKind, w http.ResponseWriter, r *http.Request) {
	targetGV := schema.GroupVersion{Group: gvk.Group, Version: gvk.Version}
	deprecated := reg.deprecatedVersions()[targetGV.Version]
	if deprecated {
		w.Header().Set("Warning", `299 - "This version of the statusz endpoint is deprecated. Please use a newer version."`)
	}

	encoder := serializerInfo.Serializer
	if encoder == nil {
		utilruntime.HandleError(fmt.Errorf("no serializer for media type %s", serializerInfo.MediaType))
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	response := statusz(componentName, reg)
	var buf bytes.Buffer
	if err := encoder.Encode(&response, &buf); err != nil {
		utilruntime.HandleError(fmt.Errorf("failed to encode response: %v", err))
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", serializerInfo.MediaType)
	w.WriteHeader(http.StatusOK)
	w.Write(buf.Bytes())
}

func statusz(componentName string, reg statuszRegistry) v1alpha1.Statusz {
	startTime := reg.processStartTime()
	upTimeSeconds := max(0, int64(time.Since(startTime).Seconds()))
	goVersion := reg.goVersion()
	binaryVersion := reg.binaryVersion().String()
	var emulationVersion string
	if reg.emulationVersion() != nil {
		emulationVersion = reg.emulationVersion().String()
	}

	paths := aggregatePaths(reg.paths())
	data := v1alpha1.Statusz{
		TypeMeta: metav1.TypeMeta{
			Kind:       Kind,
			APIVersion: fmt.Sprintf("%s/%s", GroupName, Version),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: componentName,
		},
		StartTime:        metav1.Time{Time: startTime},
		UptimeSeconds:    upTimeSeconds,
		GoVersion:        goVersion,
		BinaryVersion:    binaryVersion,
		EmulationVersion: emulationVersion,
		Paths:            paths,
	}

	return data
}

func uptime(t time.Time) string {
	upSince := int64(time.Since(t).Seconds())
	return fmt.Sprintf("%d hr %02d min %02d sec",
		upSince/3600, (upSince/60)%60, upSince%60)
}

func aggregatePaths(listedPaths []string) []string {
	paths := make(map[string]bool)
	for _, listedPath := range listedPaths {
		parts := strings.Split(listedPath, "/")
		if len(parts) < 2 || parts[1] == "" {
			continue
		}
		folder := "/" + parts[1]
		if !paths[folder] && !nonDebuggingEndpoints[folder] {
			paths[folder] = true
		}
	}

	var sortedPaths []string
	for p := range paths {
		sortedPaths = append(sortedPaths, p)
	}
	sort.Strings(sortedPaths)

	return sortedPaths
}
