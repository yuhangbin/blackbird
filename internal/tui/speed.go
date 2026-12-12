package tui

import (
	"math"
	"time"

	"blackbird/internal/core"
)

// Only the periodic refresh advances the baseline. Key and mouse events can
// update the displayed totals without shortening the measurement interval.
type speedMeter struct {
	at                   time.Time
	uploaded, downloaded uint64
	up, down             uint64 // bytes per second
}

func (r *speedMeter) sample(at time.Time, up, down uint64) {
	elapsed := at.Sub(r.at).Seconds()
	if !r.at.IsZero() && elapsed <= 0 {
		return
	}
	r.up, r.down = 0, 0
	if !r.at.IsZero() && up >= r.uploaded && down >= r.downloaded {
		r.up = uint64(math.Round(float64(up-r.uploaded) / elapsed))
		r.down = uint64(math.Round(float64(down-r.downloaded) / elapsed))
	}
	r.at, r.uploaded, r.downloaded = at, up, down
}

func (m *Model) updateStatus(st core.Status, refresh bool) {
	if !st.Listening {
		m.speed = speedMeter{}
	} else {
		if !m.status.Started.Equal(st.Started) {
			m.speed = speedMeter{at: st.Started}
		}
		if refresh {
			m.speed.sample(st.Started.Add(st.Uptime), st.Uploaded, st.Downloaded)
		}
	}
	m.status = st
}
