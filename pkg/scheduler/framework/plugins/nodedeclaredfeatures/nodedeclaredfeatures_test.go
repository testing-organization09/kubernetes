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

package nodedeclaredfeatures

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/mock"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/version"
	"k8s.io/klog/v2/ktesting"
	fwk "k8s.io/kube-scheduler/framework"
	"k8s.io/kubernetes/pkg/scheduler/framework"
	"k8s.io/kubernetes/pkg/scheduler/framework/plugins/feature"
	"k8s.io/kubernetes/pkg/scheduler/framework/runtime"
	st "k8s.io/kubernetes/pkg/scheduler/testing"

	utilfeature "k8s.io/apiserver/pkg/util/feature"
	featuregatetesting "k8s.io/component-base/featuregate/testing"
	ndf "k8s.io/component-helpers/nodedeclaredfeatures"
	ndfeatures "k8s.io/component-helpers/nodedeclaredfeatures/features"
	ndftesting "k8s.io/component-helpers/nodedeclaredfeatures/testing"
	"k8s.io/kubernetes/pkg/features"
)

// createMockFeature is a helper function to create and configure a MockFeature.
func createMockFeature(t *testing.T, name string, infer bool, minVersionStr string) *ndftesting.MockFeature {
	m := ndftesting.NewMockFeature(t)
	m.EXPECT().Name().Return(name).Maybe()
	m.EXPECT().InferForScheduling(mock.Anything).Return(infer)
	if minVersionStr != "" {
		minVersion := version.MustParseSemantic(minVersionStr)
		m.EXPECT().MinVersion().Return(minVersion).Maybe()
	} else {
		m.EXPECT().MinVersion().Return(nil).Maybe()
	}
	m.EXPECT().MaxVersion().Return(nil).Maybe()
	return m
}

func TestPreFilter(t *testing.T) {
	_, ctx := ktesting.NewTestContext(t)
	testCases := []struct {
		name              string
		pod               *v1.Pod
		nodeFeatures      []ndf.Feature
		expectedStatus    *fwk.Status
		expectedState     *preFilterState
		componenetVersion string
	}{
		{
			name:              "Pod with feature requirements",
			pod:               st.MakePod().Name("test-pod").Obj(),
			componenetVersion: "1.35.0",
			nodeFeatures: []ndf.Feature{
				createMockFeature(t, "TestFeature", true, "1.33.0"),
			},
			expectedStatus: fwk.NewStatus(fwk.Success),
			expectedState:  &preFilterState{reqs: ndf.NewFeatureSet([]string{"TestFeature"})},
		},
		{
			name:              "Pod with multiple feature requirements",
			pod:               st.MakePod().Name("test-pod").Obj(),
			componenetVersion: "1.35.0",
			nodeFeatures: []ndf.Feature{
				createMockFeature(t, "TestFeature1", true, "1.34.0"),
				createMockFeature(t, "TestFeature2", true, "1.33.0"),
			},
			expectedStatus: fwk.NewStatus(fwk.Success),
			expectedState:  &preFilterState{reqs: ndf.NewFeatureSet([]string{"TestFeature1", "TestFeature2"})},
		},
		{
			name:              "Pod with no requirements",
			pod:               st.MakePod().Name("test-pod").Obj(),
			componenetVersion: "1.35.0",
			nodeFeatures: []ndf.Feature{
				createMockFeature(t, "TestFeature", false, "1.34.0"),
			},
			expectedStatus: fwk.NewStatus(fwk.Skip),
			expectedState:  nil,
		},
		{
			name:              "Inference error due to version incompatibility",
			pod:               st.MakePod().Name("test-pod").Obj(),
			componenetVersion: "1.34.0",
			nodeFeatures: []ndf.Feature{
				createMockFeature(t, "TestFeature", true, "1.35.0"),
			},
			expectedStatus: fwk.AsStatus(fmt.Errorf("invalid pod feature requirements: feature \"TestFeature\" is not available in version 1.34.0, requires at least 1.35.0")),
			expectedState:  nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			featuregatetesting.SetFeatureGateDuringTest(t, utilfeature.DefaultFeatureGate, features.NodeDeclaredFeatures, true)

			ndfFramework, err := ndf.New(tc.nodeFeatures)
			if err != nil {
				t.Fatalf("Failed to create framework: %v", err)
			}

			plugin := &NodeDeclaredFeatures{
				ndfFramework: ndfFramework,
				version:      version.MustParseSemantic(tc.componenetVersion),
			}
			cycleState := framework.NewCycleState()
			result, status := plugin.PreFilter(ctx, cycleState, tc.pod, nil)

			if result != nil {
				t.Errorf("PreFilter should always return a nil for result")
			}

			if !status.IsSuccess() {
				if tc.expectedStatus.Code() != status.Code() {
					t.Errorf("unexpected status code: want %d, got %d", tc.expectedStatus.Code(), status.Code())
				}
				if tc.expectedStatus.Message() != status.Message() {
					t.Errorf("unexpected status message: want %q, got %q", tc.expectedStatus.Message(), status.Message())
				}
			} else if diff := cmp.Diff(tc.expectedStatus, status); diff != "" {
				t.Errorf("unexpected status (-want,+got):\n%s", diff)
			}

			if tc.expectedState != nil {
				state, err := getPreFilterState(cycleState)
				if err != nil {
					t.Fatalf("getPreFilterState returned unexpected error: %v", err)
				}
				if !tc.expectedState.reqs.Equal(state.reqs) {
					t.Errorf("unexpected preFilterState reqs: want %v, got %v", tc.expectedState.reqs, state.reqs)
				}
			} else {
				_, err := getPreFilterState(cycleState)
				if err == nil {
					t.Fatalf("get prefilter state: %v", err)
				}
			}
		})
	}
}

func TestFilter(t *testing.T) {
	_, ctx := ktesting.NewTestContext(t)
	nodeWithFeatures := st.MakeNode().Name("node-1").Obj()
	nodeWithFeatures.Status.DeclaredFeatures = []string{"TestFeature", "OtherFeature"}

	nodeWithoutFeature := st.MakeNode().Name("node-2").Obj()
	nodeWithoutFeature.Status.DeclaredFeatures = []string{"OtherFeature"}

	nodeWithNoFeatures := st.MakeNode().Name("node-3").Obj()

	testCases := []struct {
		name           string
		pod            *v1.Pod
		node           *v1.Node
		preFilterReqs  []string
		expectedStatus *fwk.Status
	}{
		{
			name:           "Node matches requirements",
			pod:            st.MakePod().Name("test-pod").Obj(),
			node:           nodeWithFeatures,
			preFilterReqs:  []string{"TestFeature"},
			expectedStatus: fwk.NewStatus(fwk.Success),
		},
		{
			name:           "Node does not match requirements",
			pod:            st.MakePod().Name("test-pod").Obj(),
			node:           nodeWithoutFeature,
			preFilterReqs:  []string{"TestFeature"},
			expectedStatus: fwk.NewStatus(fwk.UnschedulableAndUnresolvable, "node declared features check failed - unsatisfied requirements: TestFeature"),
		},
		{
			name:           "Node has no declared features",
			pod:            st.MakePod().Name("test-pod").Obj(),
			node:           nodeWithNoFeatures,
			preFilterReqs:  []string{"TestFeature"},
			expectedStatus: fwk.NewStatus(fwk.UnschedulableAndUnresolvable, "node declared features check failed - unsatisfied requirements: TestFeature"),
		},
		{
			name:           "Node with some but not all required features",
			pod:            st.MakePod().Name("test-pod").Obj(),
			node:           nodeWithoutFeature, // This node has "OtherFeature" but not "TestFeature"
			preFilterReqs:  []string{"TestFeature", "OtherFeature"},
			expectedStatus: fwk.NewStatus(fwk.UnschedulableAndUnresolvable, "node declared features check failed - unsatisfied requirements: TestFeature"),
		},
		{
			name:           "Error getting pre-filter state",
			pod:            st.MakePod().Name("test-pod").Obj(),
			node:           st.MakeNode().Name("node-1").Obj(),
			preFilterReqs:  nil, // This will cause getPreFilterState to fail
			expectedStatus: fwk.AsStatus(fmt.Errorf("error reading %q from cycle-state: %w", preFilterStateKey, fwk.ErrNotFound)),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			featuregatetesting.SetFeatureGateDuringTest(t, utilfeature.DefaultFeatureGate, features.NodeDeclaredFeatures, true)
			ndfFramework, err := ndf.New([]ndf.Feature{})
			if err != nil {
				t.Fatalf("Failed to create framework: %v", err)
			}

			plugin := &NodeDeclaredFeatures{
				ndfFramework: ndfFramework,
				version:      version.MustParseSemantic("1.30.0"),
			}
			cycleState := framework.NewCycleState()
			if tc.preFilterReqs != nil {
				cycleState.Write(preFilterStateKey, &preFilterState{reqs: ndf.NewFeatureSet(tc.preFilterReqs)})
			}

			nodeInfo := framework.NewNodeInfo()
			if tc.node != nil {
				nodeInfo.SetNode(tc.node)
			}

			status := plugin.Filter(ctx, cycleState, tc.pod, nodeInfo)
			if !status.IsSuccess() {
				if tc.expectedStatus.Code() != status.Code() {
					t.Errorf("unexpected status code: want %d, got %d", tc.expectedStatus.Code(), status.Code())
				}
				if tc.expectedStatus.Message() != status.Message() {
					t.Errorf("unexpected status message: want %q, got %q", tc.expectedStatus.Message(), status.Message())
				}
			} else if diff := cmp.Diff(tc.expectedStatus, status); diff != "" {
				t.Errorf("unexpected status (-want,+got):\n%s", diff)
			}
		})
	}
}

func TestEnqueueExtensionsNodeUpdate(t *testing.T) {
	_, ctx := ktesting.NewTestContext(t)
	logger, _ := ktesting.NewTestContext(t)

	nodeWithFeature := st.MakeNode().Name("node-1").Obj()
	nodeWithFeature.Status.DeclaredFeatures = []string{"TestFeature"}
	nodeWithOtherFeature := st.MakeNode().Name("node-2").Obj()
	nodeWithOtherFeature.Status.DeclaredFeatures = []string{"OtherFeature"}
	nodeWithoutFeatures := st.MakeNode().Name("node-3").Obj()

	ndfFramework, err := ndf.New([]ndf.Feature{})
	if err != nil {
		t.Fatalf("Failed to create ndf.New: %v", err)
	}

	plugin := &NodeDeclaredFeatures{
		ndfFramework: ndfFramework,
		version:      version.MustParseSemantic("1.30.0"),
	}

	events, err := plugin.EventsToRegister(ctx)
	if err != nil {
		t.Fatalf("EventsToRegister returned unexpected error: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("unexpected number of events: want 2, got %d", len(events))
	}

	targetPodName := "test-pod"
	testCases := []struct {
		name         string
		oldNode      *v1.Node
		newNode      *v1.Node
		expectedHint fwk.QueueingHint
	}{
		{
			name:         "Node Add with feature",
			oldNode:      nil,
			newNode:      nodeWithFeature,
			expectedHint: fwk.Queue,
		},
		{
			name:         "Node Update (Features Added)",
			oldNode:      nodeWithoutFeatures,
			newNode:      nodeWithFeature,
			expectedHint: fwk.Queue,
		},
		{
			name:         "Node Update (Features Unchanged)",
			oldNode:      nodeWithFeature,
			newNode:      nodeWithFeature,
			expectedHint: fwk.QueueSkip,
		},
		{
			name:         "Node Update (Irrelevant Features change)",
			oldNode:      nodeWithFeature,
			newNode:      nodeWithOtherFeature,
			expectedHint: fwk.Queue,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			hint, err := plugin.isSchedulableAfterNodeChange(logger, st.MakePod().Name(targetPodName).Obj(), tc.oldNode, tc.newNode)
			if err != nil {
				t.Fatalf("isSchedulableAfterNodeChange returned unexpected error: %v", err)
			}
			if tc.expectedHint != hint {
				t.Errorf("unexpected hint: want %v, got %v", tc.expectedHint, hint)
			}
		})
	}
}

func TestEnqueueExtensionsPodUpdate(t *testing.T) {
	logger, _ := ktesting.NewTestContext(t)

	targetPodName := "test-pod"
	targetPodUID := "123"

	// Test isSchedulableAfterPodUpdate
	testCases := []struct {
		name         string
		oldPod       *v1.Pod
		newPod       *v1.Pod
		setupMock    func(m *ndftesting.MockFeature)
		expectedHint fwk.QueueingHint
	}{
		{
			name:   "Pod Update adds requirement",
			oldPod: st.MakePod().Name(targetPodName).UID(targetPodUID).Obj(),
			newPod: st.MakePod().Name(targetPodName).UID(targetPodUID).Label("foo", "bar").Obj(),
			setupMock: func(m *ndftesting.MockFeature) {
				m.EXPECT().InferForScheduling(mock.Anything).Return(false).Once()
				m.EXPECT().InferForScheduling(mock.Anything).Return(true).Once()
				m.EXPECT().Name().Return("TestFeature").Maybe()
				m.EXPECT().MinVersion().Return(version.MustParseSemantic("1.30.0")).Maybe()
				m.EXPECT().MaxVersion().Return(nil).Maybe()
			},
			expectedHint: fwk.Queue,
		},
		{
			name:   "Pod Update removes requirement",
			oldPod: st.MakePod().Name(targetPodName).UID(targetPodUID).Label("foo", "bar").Obj(),
			newPod: st.MakePod().Name(targetPodName).UID(targetPodUID).Obj(),
			setupMock: func(m *ndftesting.MockFeature) {
				m.EXPECT().InferForScheduling(mock.Anything).Return(true).Once()
				m.EXPECT().InferForScheduling(mock.Anything).Return(false).Once()
				m.EXPECT().Name().Return("TestFeature").Maybe()
				m.EXPECT().MinVersion().Return(version.MustParseSemantic("1.30.0")).Maybe()
				m.EXPECT().MaxVersion().Return(nil).Maybe()
			},
			expectedHint: fwk.Queue,
		},
		{
			name:   "Pod Update with no change in requirements",
			oldPod: st.MakePod().Name(targetPodName).UID(targetPodUID).Obj(),
			newPod: st.MakePod().Name(targetPodName).UID(targetPodUID).Obj(),
			setupMock: func(m *ndftesting.MockFeature) {
				m.EXPECT().InferForScheduling(mock.Anything).Return(false)
				m.EXPECT().Name().Return("TestFeature").Maybe()
				m.EXPECT().MinVersion().Return(version.MustParseSemantic("1.30.0")).Maybe()
				m.EXPECT().MaxVersion().Return(nil).Maybe()
			},
			expectedHint: fwk.QueueSkip,
		},
		{
			name:   "Inference error",
			oldPod: st.MakePod().Name(targetPodName).Obj(),
			newPod: st.MakePod().Name(targetPodName).Obj(),
			setupMock: func(m *ndftesting.MockFeature) {
				m.EXPECT().InferForScheduling(mock.Anything).Return(true).Maybe()
				m.EXPECT().Name().Return("TestFeature").Maybe()
				m.EXPECT().MinVersion().Return(version.MustParseSemantic("1.31.0")).Maybe()
				m.EXPECT().MaxVersion().Return(nil).Maybe()
			},
			expectedHint: fwk.QueueSkip, // Error should result in fwk.QueueSkip
		},
		{
			name:   "Updated pod not the same as target pod",
			oldPod: st.MakePod().Name("another-test-pod").UID("456").Label("foo", "bar").Obj(),
			newPod: st.MakePod().Name("another-test-pod").UID("456").Obj(),
			setupMock: func(m *ndftesting.MockFeature) {
				// No calls expected on the mock for *this* plugin instance
			},
			expectedHint: fwk.QueueSkip,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockF := ndftesting.NewMockFeature(t)
			tc.setupMock(mockF)

			ndfFramework, err := ndf.New([]ndf.Feature{mockF})
			if err != nil {
				t.Fatalf("Failed to create ndf.New: %v", err)
			}
			plugin := &NodeDeclaredFeatures{
				ndfFramework: ndfFramework,
				version:      version.MustParseSemantic("1.30.0"),
			}
			hint, err := plugin.isSchedulableAfterPodUpdate(logger, st.MakePod().Name(targetPodName).UID(targetPodUID).Obj(), tc.oldPod, tc.newPod)
			if err != nil {
				t.Fatalf("isSchedulableAfterPodUpdate returned unexpected error: %v", err)
			}
			if tc.expectedHint != hint {
				t.Errorf("unexpected hint: want %v, got %v", tc.expectedHint, hint)
			}
		})
	}
}

func TestNew(t *testing.T) {
	_, ctx := ktesting.NewTestContext(t)
	fh, err := runtime.NewFramework(ctx, nil, nil)
	if err != nil {
		t.Fatalf("Failed to create framework: %v", err)
	}
	originalFeatures := ndfeatures.AllFeatures
	testCases := []struct {
		name             string
		features         feature.Features
		setup            func()
		wantErr          bool
		wantErrMsg       string
		wantPluginNil    bool
		wantFrameworkNil bool
	}{
		{
			name:             "feature disabled",
			features:         feature.Features{EnableNodeDeclaredFeatures: false},
			wantErr:          false,
			wantPluginNil:    false,
			wantFrameworkNil: true,
		},
		{
			name:             "feature enabled success",
			features:         feature.Features{EnableNodeDeclaredFeatures: true},
			wantErr:          false,
			wantPluginNil:    false,
			wantFrameworkNil: false,
		},
		{
			name:     "feature enabled error on helper creation",
			features: feature.Features{EnableNodeDeclaredFeatures: true},
			setup: func() {
				ndfeatures.AllFeatures = nil
			},
			wantErr:       true,
			wantErrMsg:    "failed to create node feature helper: registry must not be nil",
			wantPluginNil: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setup != nil {
				tc.setup()
				defer func() {
					ndfeatures.AllFeatures = originalFeatures
				}()
			}

			p, err := New(ctx, nil, fh, tc.features)

			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantErrMsg) {
					t.Errorf("error message %q does not contain %q", err.Error(), tc.wantErrMsg)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if tc.wantPluginNil {
				if p != nil {
					t.Errorf("expected plugin to be nil, got %v", p)
				}
			} else {
				if p == nil {
					t.Fatalf("expected plugin to be non-nil, got nil")
				}

				pl := p.(*NodeDeclaredFeatures)
				if tc.wantFrameworkNil {
					if pl.ndfFramework != nil {
						t.Errorf("expected ndfFramework to be nil, got %v", pl.ndfFramework)
					}
				} else if pl.ndfFramework == nil {
					t.Errorf("expected ndfFramework to be non-nil, got nil")
				}
			}
		})
	}
}
