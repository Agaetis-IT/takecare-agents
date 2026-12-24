// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package roleinfo exports takecare_role_info: what each role of the staff
// is now, read from its status at every scrape, so that a role gone is a
// series gone and nothing is kept between two scrapes.
package roleinfo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/telemetry/semconv"
)

// listTimeout bounds the reads of one scrape: the reader is the manager's
// cache, so they are local.
const listTimeout = 5 * time.Second

// help is the metric's description.
const help = "The staff's roles now, from their status: role (the role's kind), name, effective level and Ready (true, false, unknown). 1 per role (the roles live in the operator's namespace)."

// The labels: role is the role's kind (TakeCareDoc, …), the label name
// every role metric gives it.
var desc = prometheus.NewDesc(semconv.MetricRoleInfo, help, []string{"role", "name", "level", "ready"}, nil)

// Collector lists the roles at each scrape.
type Collector struct {
	// Reader is the manager's cached client, which watches the roles.
	Reader client.Reader
	Log    logr.Logger
}

// Register registers c, once per process: when a collector of this
// metric is already registered (a second setup in the same process), that
// one stays.
func Register(reg prometheus.Registerer, c *Collector) error {
	err := reg.Register(c)
	if _, already := errors.AsType[prometheus.AlreadyRegisteredError](err); err != nil && !already {
		return fmt.Errorf("register %s: %w", semconv.MetricRoleInfo, err)
	}
	return nil
}

// Describe sends the one metric's description.
func (c *Collector) Describe(ch chan<- *prometheus.Desc) { ch <- desc }

// row is one role's labels.
type row struct{ kind, name, level, ready string }

// Collect reads every role kind and sends one series per distinct labels;
// a kind that cannot be read is logged and left out of this scrape.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
	defer cancel()
	n := map[row]float64{}
	add := func(kind, name string, st *v1alpha1.RoleStatus) {
		n[row{kind: kind, name: name, level: string(st.Level), ready: ready(st.Conditions)}]++
	}
	var docs v1alpha1.TakeCareDocList
	if c.list(ctx, &docs, v1alpha1.KindTakeCareDoc) {
		for i := range docs.Items {
			add(v1alpha1.KindTakeCareDoc, docs.Items[i].Name, &docs.Items[i].Status.RoleStatus)
		}
	}
	var kines v1alpha1.TakeCareKineList
	if c.list(ctx, &kines, v1alpha1.KindTakeCareKine) {
		for i := range kines.Items {
			add(v1alpha1.KindTakeCareKine, kines.Items[i].Name, &kines.Items[i].Status.RoleStatus)
		}
	}
	var mecanos v1alpha1.TakeCareMecanoList
	if c.list(ctx, &mecanos, v1alpha1.KindTakeCareMecano) {
		for i := range mecanos.Items {
			add(v1alpha1.KindTakeCareMecano, mecanos.Items[i].Name, &mecanos.Items[i].Status.RoleStatus)
		}
	}
	var intendants v1alpha1.TakeCareIntendantList
	if c.list(ctx, &intendants, v1alpha1.KindTakeCareIntendant) {
		for i := range intendants.Items {
			add(v1alpha1.KindTakeCareIntendant, intendants.Items[i].Name, &intendants.Items[i].Status.RoleStatus)
		}
	}
	var coaches v1alpha1.TakeCareCoachList
	if c.list(ctx, &coaches, v1alpha1.KindTakeCareCoach) {
		for i := range coaches.Items {
			add(v1alpha1.KindTakeCareCoach, coaches.Items[i].Name, &coaches.Items[i].Status.RoleStatus)
		}
	}
	for r, v := range n {
		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, v, r.kind, r.name, r.level, r.ready)
	}
}

func (c *Collector) list(ctx context.Context, l client.ObjectList, kind string) bool {
	if err := c.Reader.List(ctx, l); err != nil {
		c.Log.Error(err, "list the roles for takecare_role_info", "kind", kind)
		return false
	}
	return true
}

// ready is the Ready condition's status in lower case, unknown when absent.
func ready(conds []metav1.Condition) string {
	switch c := meta.FindStatusCondition(conds, v1alpha1.ConditionReady); {
	case c == nil:
		return "unknown"
	case c.Status == metav1.ConditionTrue:
		return "true"
	case c.Status == metav1.ConditionFalse:
		return "false"
	}
	return "unknown"
}
