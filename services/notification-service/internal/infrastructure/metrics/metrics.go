// Package metrics exposes the sending metrics to Prometheus.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
)

// Delivery implements application.Recorder.
type Delivery struct {
	Attempts  *prometheus.CounterVec
	Completed *prometheus.CounterVec
	Due       prometheus.Gauge
	Waiting   prometheus.Gauge
	OldestDue prometheus.Gauge
}

// NewDelivery registers the metrics.
func NewDelivery(reg prometheus.Registerer) *Delivery {
	d := &Delivery{
		Attempts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "commerceflow_notification_attempts_total",
			Help: "Send attempts, by result: sent, transient, permanent.",
		}, []string{"type", "result"}),
		Completed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "commerceflow_notifications_finished_total",
			Help: "Notifications that reached a final status: SENT, FAILED, EXPIRED, NO_RECIPIENT.",
		}, []string{"type", "status"}),
		Due: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "commerceflow_notifications_due",
			Help: "Unsent mails with a known recipient, including those waiting for a retry.",
		}),
		Waiting: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "commerceflow_notifications_waiting_for_recipient",
			Help: "Unsent mails whose recipient is not known yet.",
		}),
		OldestDue: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "commerceflow_notification_oldest_due_age_seconds",
			Help: "Age of the oldest unsent mail with a known recipient.",
		}),
	}
	reg.MustRegister(d.Attempts, d.Completed, d.Due, d.Waiting, d.OldestDue)
	return d
}

func (d *Delivery) Attempt(t domain.Type, result string) {
	d.Attempts.WithLabelValues(string(t), result).Inc()
}

func (d *Delivery) Finished(t domain.Type, status domain.Status) {
	d.Completed.WithLabelValues(string(t), string(status)).Inc()
}

func (d *Delivery) Backlog(b application.Backlog) {
	d.Due.Set(float64(b.Due))
	d.Waiting.Set(float64(b.WaitingForRecipient))
	d.OldestDue.Set(b.OldestDue.Seconds())
}
