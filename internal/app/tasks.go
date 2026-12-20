package app

import (
	"context"
	"fmt"
	"time"
)

func (p *Plugin) RunTask(ctx context.Context, name string, _ time.Time) error {
	if name != "maintenance" {
		return fmt.Errorf("unknown task %q", name)
	}
	_, err := p.scanAccounts(ctx, true)
	return err
}
