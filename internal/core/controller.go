package core

// Controller commits settings together with their effect on a local session.
// Callers serialize mutations and handle system proxy ownership before Stop.
type Controller struct {
	*ConnectionSession
	Path, Listen string
	Settings     Settings
}

func (c *Controller) Start(next Settings) error {
	if err := c.ConnectionSession.Start(c.Listen, next.Config()); err != nil {
		return err
	}
	if c.Settings.Selected != next.Selected {
		if err := next.Save(c.Path); err != nil {
			c.ConnectionSession.Stop()
			return err
		}
	}
	c.Settings = next
	return nil
}

func (c *Controller) Save(next Settings) error {
	if err := next.Save(c.Path); err != nil {
		return err
	}
	c.Update(next.Config())
	c.Settings = next
	return nil
}

func (c *Controller) Stop() error {
	c.ConnectionSession.Stop()
	return nil
}
