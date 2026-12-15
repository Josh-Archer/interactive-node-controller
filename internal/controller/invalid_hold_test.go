package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	availabilityv1alpha1 "github.com/Josh-Archer/interactive-node-controller/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
)

func (f *scheduleFixture) assertHoldInvalid(value string) {
	f.t.Helper()
	f.refresh()
	condition := meta.FindStatusCondition(f.activity.Status.Conditions, InvalidHoldCondition)
	if condition == nil || condition.Status != metav1.ConditionTrue || condition.Reason != "InvalidHold" {
		f.t.Fatalf("hold condition = %#v", condition)
	}
	for _, want := range []string{HoldAnnotation, `"` + value + `"`, "must be a positive duration", "live activity and heartbeat protection still apply"} {
		if !strings.Contains(condition.Message, want) {
			f.t.Fatalf("message %q missing %q", condition.Message, want)
		}
	}
	// The operator's value is preserved so it can be corrected, never anchored.
	if f.activity.Annotations[HoldAnnotation] != value {
		f.t.Fatalf("hold annotation = %#v", f.activity.Annotations)
	}
	if _, anchored := f.activity.Annotations[holdStartAnnotation]; anchored {
		f.t.Fatalf("invalid hold was anchored: %#v", f.activity.Annotations)
	}
}

// An invalid hold annotation used to make Reconcile return an error before any
// taint was reconciled, so a stale or gaming host kept whatever taints it had.
func TestInvalidHoldDoesNotBlockProtection(t *testing.T) {
	now := time.Date(2026, 8, 24, 20, 0, 0, 0, time.UTC)
	for _, value := range []string{"2 hours", "0s", "-30m", "forever"} {
		cases := []struct {
			name   string
			mutate func(*availabilityv1alpha1.NodeActivity)
			value  string
			effect corev1.TaintEffect
		}{
			{
				name: "stale heartbeat",
				mutate: func(a *availabilityv1alpha1.NodeActivity) {
					a.Status.HeartbeatAt = now.Add(-time.Hour)
				},
				value: "unavailable", effect: corev1.TaintEffectNoSchedule,
			},
			{
				name: "active game",
				mutate: func(a *availabilityv1alpha1.NodeActivity) {
					a.Status.State = availabilityv1alpha1.StateActive
					a.Status.Activity = availabilityv1alpha1.ActivityGame
				},
				value: "active", effect: corev1.TaintEffectNoSchedule,
			},
			{
				name:   "fresh idle fails closed",
				mutate: func(*availabilityv1alpha1.NodeActivity) {},
				value:  "unavailable", effect: corev1.TaintEffectNoSchedule,
			},
		}
		for _, tc := range cases {
			t.Run(value+"/"+tc.name, func(t *testing.T) {
				f := newIdleFixture(t, now)
				f.activity.Annotations = map[string]string{HoldAnnotation: value}
				tc.mutate(f.activity)
				f.write(namespaceName{}, func(a *availabilityv1alpha1.NodeActivity) {
					a.Annotations = f.activity.Annotations
					a.Status = f.activity.Status
				})
				f.reconcile(nil)
				f.assertTaint(tc.value, tc.effect)
				f.assertHoldInvalid(value)
				if tc.name == "fresh idle fails closed" && f.activity.Status.Admission.Reason != admissionInvalidHold {
					t.Fatalf("admission = %#v", f.activity.Status.Admission)
				}
			})
		}
	}
}

func TestFixingInvalidHoldAppliesAndClearsCondition(t *testing.T) {
	now := time.Date(2026, 8, 24, 20, 0, 0, 0, time.UTC)
	f := newIdleFixture(t, now)
	f.write(namespaceName{}, func(a *availabilityv1alpha1.NodeActivity) {
		a.Annotations = map[string]string{HoldAnnotation: "2 hours"}
	})
	f.reconcile(nil)
	f.assertHoldInvalid("2 hours")

	f.write(namespaceName{}, func(a *availabilityv1alpha1.NodeActivity) {
		a.Annotations[HoldAnnotation] = "2h"
	})
	// The first pass anchors hold-start; the second applies the hold.
	for i := 0; i < 2; i++ {
		if _, err := f.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: f.activity.Namespace, Name: f.activity.Name}}); err != nil {
			t.Fatal(err)
		}
	}
	f.assertTaint(f.r.Policy.InteractiveValue, corev1.TaintEffectPreferNoSchedule)
	condition := meta.FindStatusCondition(f.activity.Status.Conditions, InvalidHoldCondition)
	if condition == nil || condition.Status != metav1.ConditionFalse || condition.Reason != "HoldValid" {
		t.Fatalf("hold condition = %#v", condition)
	}
	if f.activity.Status.Admission.Reason != admissionHold {
		t.Fatalf("admission = %#v", f.activity.Status.Admission)
	}
	if f.activity.Annotations[holdStartAnnotation] == "" {
		t.Fatalf("hold was not anchored: %#v", f.activity.Annotations)
	}
}

func TestValidHoldDoesNotSetInvalidHoldCondition(t *testing.T) {
	now := time.Date(2026, 8, 24, 20, 0, 0, 0, time.UTC)
	f := newIdleFixture(t, now)
	f.reconcile(nil)
	f.refresh()
	if condition := meta.FindStatusCondition(f.activity.Status.Conditions, InvalidHoldCondition); condition != nil {
		t.Fatalf("hold condition = %#v", condition)
	}
}
