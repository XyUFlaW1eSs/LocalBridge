//go:build !windows

package tray

type Callbacks struct {
	Tooltip       string
	ConsoleURL    string
	IsRunning     func() bool
	OnOpenWindow  func()
	OnToggleProxy func()
	OnQuit        func()
}

type Controller struct{}

func Run(_ Callbacks, ready func(*Controller)) {
	if ready != nil {
		ready(&Controller{})
	}
}

func (c *Controller) Close() {}
