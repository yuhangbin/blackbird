package tui

import (
	tea "charm.land/bubbletea/v2"
	"strings"
	"testing"
)

type installController struct {
	*testController
	installs int
	pending  bool
}

func (c *installController) OfferHelper() bool { return c.installs == 0 }
func (c *installController) InstallHelper() (bool, string, error) {
	c.installs++
	return !c.pending, "等待批准", nil
}

func TestFirstEnableHelper(t *testing.T) {
	for _, scenario := range []string{"enable", "cancel", "pending", "fallback"} {
		t.Run(scenario, func(t *testing.T) {
			m, c := withSystem(t)
			h := &installController{testController: c, pending: scenario == "pending"}
			m.SetSystemProxy(h, nil)
			keypress(m, 's')
			keypress(m, 'p')
			if m.dialog != confirmHelper || !strings.Contains(m.View().Content, "辅助服务") || h.installs != 0 {
				t.Fatal("did not ask first")
			}
			switch scenario {
			case "cancel":
				m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
				if h.installs != 0 || c.attempts != 0 || m.dialog != none {
					t.Fatal("cancel changed state")
				}
			case "fallback":
				keypress(m, 'n')
				if !c.managed || h.installs != 0 {
					t.Fatal("fallback not used")
				}
			default:
				_, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
				_, enable := m.Update(cmd())
				if scenario == "pending" {
					if c.attempts != 0 || enable != nil || !strings.Contains(m.notice, "等待批准") {
						t.Fatal("pending approval triggered a proxy change")
					}
					return
				}
				if enable == nil {
					t.Fatal("approved registration did not continue")
				}
				m.Update(enable())
				if !c.managed || h.installs != 1 {
					t.Fatal("registration not completed")
				}
				keypress(m, 'p')
				keypress(m, 'p')
				if !c.managed || h.installs != 1 || m.dialog != none {
					t.Fatal("prompt repeated")
				}
			}
		})
	}
}
