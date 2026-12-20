package metrics

import (
	"time"

	prom "github.com/prometheus/client_golang/prometheus"
)

// counterAddLabels wraps Add of prom.Counter using positional label values.
func counterAddLabels(counterVec *prom.CounterVec, value int, lvs ...string) error {
	counter, err := counterVec.GetMetricWithLabelValues(lvs...)
	if err != nil {
		return err
	}
	counter.Add(float64(value))
	return nil
}

// histogramObserveLabels wraps Observe of prom.Observer using positional label values.
func histogramObserveLabels(histogramVec *prom.HistogramVec, value time.Duration, lvs ...string) error {
	histogram, err := histogramVec.GetMetricWithLabelValues(lvs...)
	if err != nil {
		return err
	}
	histogram.Observe(value.Seconds())
	return nil
}
