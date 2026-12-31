package server

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"godbmanager/internal/engine"
)

// names answers what IntelliSense in the browser asks for (ADR-0008 §3): a
// list of databases, the objects of a database, the columns of
// objects, or their parameters.
// It runs on the catalog connections, never on the tab's own, so it works
// while the tab runs a query.
func (q *querySocket) names(ctx context.Context, t *tab, m inMsg) {
	out := oeResultMsg{Type: "names", Tab: m.Tab, Req: m.Req}
	select {
	case q.nmSem <- struct{}{}:
		defer func() { <-q.nmSem }()
	case <-ctx.Done():
		return
	}
	nctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	data, err := namesCall(nctx, t.srv, t.caps, m)
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("The names were not read in 30 seconds.")
	}
	if err != nil {
		out.Error = err.Error()
	} else {
		out.Data = data
	}
	q.send(out)
}

func namesCall(ctx context.Context, srv engine.Server, caps engine.Capabilities, m inMsg) (any, error) {
	src, ok := srv.(engine.NameSource)
	if !ok || !caps.Features.Completion {
		return nil, errors.New("IntelliSense is not available for this server.")
	}
	var args struct {
		Have string  `json:"have"`
		IDs  []int64 `json:"ids"`
	}
	if len(m.Data) > 0 {
		if err := json.Unmarshal(m.Data, &args); err != nil {
			return nil, errors.New("malformed arguments")
		}
	}
	switch m.Call {
	case "databases":
		return src.DatabaseNames(ctx)
	case "objects":
		return src.ObjectNames(ctx, m.DB, args.Have)
	case "columns":
		cols, err := src.ColumnNames(ctx, m.DB, args.IDs)
		if err != nil {
			return nil, err
		}
		return byID(cols), nil
	case "info":
		info, err := src.ObjectInfo(ctx, m.DB, args.IDs)
		if err != nil {
			return nil, err
		}
		return byID(info), nil
	}
	return nil, errors.New("unknown call")
}

func byID[T any](m map[int64]T) map[string]T {
	out := make(map[string]T, len(m))
	for id, x := range m {
		out[strconv.FormatInt(id, 10)] = x
	}
	return out
}
