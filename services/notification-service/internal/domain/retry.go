package domain

import "time"

// Retry is the schedule for mails that failed for a passing reason.
type Retry struct {
	Base        time.Duration // delay after the first attempt, doubled after each further one
	Cap         time.Duration
	MaxAttempts int
}

// DefaultRetry gives 12 attempts over about 12 hours.
var DefaultRetry = Retry{Base: 30 * time.Second, Cap: 4 * time.Hour, MaxAttempts: 12}

// Exhausted says whether no further attempt may follow attempt number attempts.
func (r Retry) Exhausted(attempts int) bool { return attempts >= r.MaxAttempts }

// Delay is the wait after the given attempt. jitter in [0,1) adds up to a tenth.
func (r Retry) Delay(attempts int, jitter float64) time.Duration {
	d := r.Base
	for i := 1; i < attempts && d < r.Cap; i++ {
		d *= 2
	}
	d = min(d, r.Cap)
	return d + time.Duration(jitter*float64(d)/10)
}
