package datadog

import (
	"fmt"
	"strings"

	"o11y-migrate/internal/model"
)

// New Relic evaluates a condition on buckets of aggregation_window seconds and
// fires when the threshold is breached in ALL buckets (or AT_LEAST_ONCE) during
// threshold_duration. Datadog's "avg(last_5m):x > T" instead aggregates the whole
// window into one number. When the two differ, the query is rewritten so that
// Datadog sees the same buckets:
//
//	<outer>(last_5m):<space>:metric{...}.rollup(<method>, <aggregation_window>) > T
//
// with outer = min (ALL, above) / max (AT_LEAST_ONCE, above) and the reverse for
// "below". Where that is not possible the result is marked auto_warn with the
// exact difference, and count thresholds are scaled by the number of buckets.

// termSeparators join several metric terms in one body (ratios, arithmetic).
var termSeparators = []string{" / ", " * ", " + ", " - "}

// singleTerm reports whether body is one metric term (braces are ignored, so
// "by {host}" and "{env:x}" do not count).
func singleTerm(body string) bool {
	depth := 0
	var sb strings.Builder
	for _, r := range body {
		switch r {
		case '{', '(':
			depth++
		case '}', ')':
			depth--
		default:
			if depth == 0 {
				sb.WriteRune(r)
			}
		}
	}
	rest := sb.String()
	for _, sep := range termSeparators {
		if strings.Contains(rest, sep) {
			return false
		}
	}
	return true
}

// occurrence returns the signal to render for a STATIC condition and the factor
// to multiply thresholds by (1 when nothing is scaled).
func (b *builder) occurrence(sig *signal, crit *model.Threshold, cmp string, w window) (*signal, float64) {
	agg := b.rule.AggregationWindow
	if agg <= 0 {
		agg = 60
	}
	dur := crit.ThresholdDuration
	if dur <= 0 {
		dur = agg
	}
	if sig.heartbeat {
		return sig, 1 // fires through no-data handling; buckets do not apply
	}
	below := isBelow(cmp)
	exactCmp := cmp == ">" || cmp == ">=" || cmp == "<" || cmp == "<="
	if sig.ratioNum != "" && exactCmp && sig.monType == "query alert" {
		return b.ratioSignal(sig, crit, below, agg, dur, w), 1
	}
	if dur <= agg {
		return sig, 1
	}
	n := float64(dur) / float64(agg)
	occ := strings.ToUpper(crit.ThresholdOccurrences)
	if occ == "" {
		occ = "ALL"
	}
	occLabel := "every one"
	if occ == "AT_LEAST_ONCE" {
		occLabel = "at least one"
	}

	if sig.monType == "query alert" && !sig.heartbeat && sig.timeAgg != "percentile" && exactCmp {
		method := "avg"
		switch {
		case sig.additive || sig.timeAgg == "sum":
			method = "sum"
		case sig.timeAgg == "min" || sig.timeAgg == "max":
			method = sig.timeAgg
			if sig.decreasing {
				method = flipExtreme(method) // the rollup sits inside the transform
			}
		}
		roll := fmt.Sprintf(".rollup(%s, %d)", method, agg)
		body := ""
		switch {
		case sig.exprTmpl != "" && len(sig.operands) > 0:
			// each operand gets its own rollup: query1.rollup(..) - query2.rollup(..)
			body = sig.expand(func(o operand) string { return o.query + roll })
		case sig.exprTmpl == "" && singleTerm(sig.body):
			// Datadog rejects min/max monitors on .as_count() queries; the explicit
			// rollup(sum, N) already counts per bucket.
			body = strings.ReplaceAll(sig.body, ".as_count()", "") + roll
		}
		if body != "" {
			outer := "min"
			if (occ == "ALL") == below {
				outer = "max"
			}
			s2 := *sig
			s2.timeAgg, s2.body = outer, body
			b.note("threshold must be breached in %s of the %d x %ds buckets: written as %s(%s) over .rollup(%s, %d), which Datadog evaluates the same way",
				occLabel, int(n+0.5), agg, outer, w.Metric(), method, agg)
			return &s2, 1
		}
	}

	// Not expressible as buckets. Scale counts so one bucket's threshold applies
	// to the whole window, and say plainly that the rule is an approximation.
	if sig.additive && sig.timeAgg != "percentile" {
		s2 := *sig
		inner := sig.conv
		s2.conv = func(v float64) float64 {
			if inner != nil {
				v = inner(v)
			}
			return v * n
		}
		b.warn("New Relic needs the threshold in %s of the %d x %ds buckets; this query cannot be bucketed in Datadog, so the thresholds were multiplied by %s and applied to the whole %s window (an average rate, not per-bucket)",
			occLabel, int(n+0.5), agg, fmtNum(n), w.Metric())
		return &s2, n
	}
	b.warn("New Relic needs the threshold in %s of the %d x %ds buckets; Datadog evaluates one aggregate over the whole %s window, so firing differs (a short spike can fire, or a long one be averaged out)",
		occLabel, int(n+0.5), agg, w.Metric())
	return sig, 1
}

// ratioSignal renders percentage() monitors: each part is rolled up on its own
// (sum per bucket) and divided, then the buckets are combined like any other
// condition. With one bucket the rollup covers the whole window.
func (b *builder) ratioSignal(sig *signal, crit *model.Threshold, below bool, agg, dur int, w window) *signal {
	s2 := *sig
	rollSecs, outer := agg, "avg"
	if dur > agg {
		occ := strings.ToUpper(crit.ThresholdOccurrences)
		outer = "min"
		if (occ != "AT_LEAST_ONCE") == below {
			outer = "max"
		}
	} else {
		rollSecs = w.Minutes * 60
	}
	roll := fmt.Sprintf(".rollup(sum, %d)", rollSecs)
	s2.timeAgg = outer
	num := strings.ReplaceAll(sig.ratioNum, ".as_count()", "")
	den := strings.ReplaceAll(sig.ratioDen, ".as_count()", "")
	s2.body = fmt.Sprintf("%s%s / %s%s * 100", num, roll, den, roll)
	if dur > agg {
		b.note("the percentage is computed per %ds bucket (each part rolled up on its own) and the threshold must hold in %s buckets over %s", agg, map[bool]string{true: "all", false: "at least one of the"}[strings.ToUpper(crit.ThresholdOccurrences) != "AT_LEAST_ONCE"], w.Metric())
	}
	return &s2
}
