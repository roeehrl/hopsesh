package app

import (
	"context"
	"fmt"

	"github.com/roeehrl/hopsesh/internal/core/audit"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
)

// ReceiptRecovery is what retrying a journal's lineage acknowledgements did.
type ReceiptRecovery struct {
	Journal string `json:"journal"`
	journal.ReceiptCounts
}

// RecoverReceipts retries only the durable metadata acknowledgments of one journal.
// Native destination guards remain mandatory, and an undone journal cannot be revived.
func (a *App) RecoverReceipts(ctx context.Context, id string) error {
	_, err := a.RecoverReceiptsWith(ctx, id, journal.RecoverOptions{})
	return err
}

// RecoverReceiptsWith is RecoverReceipts with options (dropping receipts whose session's
// lineage went another way since), reporting what is written, dropped and still pending.
func (a *App) RecoverReceiptsWith(ctx context.Context, id string, o journal.RecoverOptions) (*ReceiptRecovery, error) {
	j, err := journal.Load(a.StateDir, id)
	if err != nil {
		return nil, err
	}
	if j.Undone {
		return nil, fmt.Errorf("this operation was undone; receipts cannot be retried")
	}
	machines := map[string]*host.Machine{}
	defer func() {
		for _, m := range machines {
			m.Close()
		}
	}()
	connect := func(name string) (*host.Machine, error) {
		m := machines[name]
		if m == nil {
			h := a.Cfg.FindHost(name)
			if h == nil {
				return nil, fmt.Errorf("%s is not a configured machine", name)
			}
			var e error
			m, e = a.Connect(ctx, *h)
			if e != nil {
				return nil, e
			}
			machines[name] = m
		}
		return m, nil
	}
	fsFor := func(name string) (host.FS, error) {
		if name == LocalName() {
			return host.LocalFS(), nil
		}
		m, err := connect(name)
		if err != nil {
			return nil, err
		}
		return m.FS(ctx)
	}
	err = j.RecoverReceiptsOpts(ctx, journal.Reach{FS: fsFor, Sessions: a.undoSessions(false, connect)}, o)
	a.Audit.Write(audit.Entry{Action: "lineage-retry", Detail: map[string]any{"journal": j.ID, "ok": err == nil, "skipConflicts": o.SkipConflicts}})
	return &ReceiptRecovery{Journal: j.ID, ReceiptCounts: j.Counts()}, err
}
