package darkroom

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/google/uuid"
	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/imageedit"
)

func (s *Service) process(ctx context.Context, ds string, b Batch, i int, t EditTarget, work *run) (string, bool, error) {
	base, raw, e := s.read(ctx, ds, t.Target)
	if e != nil {
		return "", false, e
	}
	p, observer, e := s.profiles(ctx, b)
	if e != nil {
		return "", false, e
	}
	var sel imageedit.Selection
	if t.Selection != nil {
		sel = *t.Selection
	}
	// Each dispatch checks the original, private revision, and both services
	// again. A stop, removed member or changed profile cannot advance the run.
	dispatch := func(stage string, round int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := s.Library.Check(ctx, ds, base); err != nil {
			return err
		}
		if _, _, err := s.profiles(ctx, b); err != nil {
			return err
		}
		return work.dispatch(ctx, i, stage, round)
	}
	if t.Mode == "auto" {
		preview, e := imageedit.EncodeDisplay(raw, 1600)
		if e != nil {
			return "", false, e
		}
		if e = dispatch("locating", 0); e != nil {
			return "", false, e
		}
		text, e := s.Gateway.ObserveImages(ctx, *observer, locatePrompt+b.Prompt, [][]byte{preview})
		if e != nil {
			return "", false, e
		}
		sel, e = locate(text)
		if e != nil {
			return "", false, e
		}
	}
	mode := p.MaskMode()
	if t.Mode == "whole" {
		mode = "whole"
	}
	var png []byte
	var report imageedit.Report
	var observed bool
	var rounds int
	var issue error
	var instruction string
	for round := 1; round <= b.MaxRounds; round++ {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		// Always go back to the same immutable input and the original mask.
		// More surrounding context gives a retry room to match the background.
		work.update(i, "preparing", round, nil, "")
		frame, req, err := prepare(raw, p, strings.TrimSpace(b.Prompt+"\n"+instruction), mode, sel, 96*(round-1))
		if err != nil {
			return "", false, err
		}
		if err = dispatch("editing", round); err != nil {
			return "", false, err
		}
		result, err := s.Gateway.Do(ctx, p, req, func(remote string) error {
			return s.Library.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
				res, e := tx.ExecContext(ctx, "UPDATE dataset_image_requests SET remote_id=? WHERE dataset_id=? AND id=?", remote, ds, b.RequestID)
				if e != nil {
					return e
				}
				if n, _ := res.RowsAffected(); n != 1 {
					return datasetimages.ErrMissing
				}
				return nil
			})
		})
		if ctx.Err() != nil {
			return "", false, errors.Join(err, ctx.Err())
		}
		if result.Partial && len(result.Images) > 0 {
			// Keep a valid image for review, but never dispatch another paid
			// request after a failed download or incomplete provider response.
			issue, err = err, nil
			if issue == nil {
				issue = &aigateway.Failure{Code: "incomplete_response", Uncertain: true}
			}
		}
		if err == nil && len(result.Images) == 0 {
			err = &aigateway.Failure{Code: "empty_response", Uncertain: true}
		}
		if err == nil {
			work.update(i, "validating", round, nil, "")
			var next []byte
			var check imageedit.Report
			next, check, err = frame.Compose(result.Images[0])
			// Replace the last completed result only after its successor passes
			// the hard pixel check. Never store a partially composed retry.
			if err == nil {
				png, report = next, check
			}
		}
		if err != nil {
			if issue != nil {
				err = errors.Join(issue, err)
			}
			if len(png) == 0 {
				return "", false, err
			}
			report.Warn("retry_failed")
			issue = err
			break
		}
		if len(result.Images) > 1 {
			report.Warn("unexpected_count")
		}
		if result.Partial {
			report.Warn("partial_response")
		}
		rounds = round
		observed = false
		if observer == nil || issue != nil {
			break
		}
		images, e := frame.Observation(png)
		if e == nil {
			e = dispatch("observing", round)
		}
		if e == nil {
			var text string
			text, e = s.Gateway.ObserveImages(ctx, *observer, judgePrompt+b.Prompt, images)
			if e == nil {
				e = judge(text, &report)
			}
		}
		observed = e == nil
		if e != nil {
			report.Warn("observation_failed")
			issue = e
			break
		}
		instruction = refinement(report)
		if instruction == "" {
			break
		}
	}
	if _, e = s.Library.Check(ctx, ds, base); e != nil {
		return "", false, errors.Join(issue, e)
	}
	risk := len(report.Warnings) > 0 || datasetimages.SHA(png) == base.SHA
	detail := datasetimages.Row{"method": "ai", "quality": report, "prompt": b.Prompt, "rounds": rounds, "requests": work.snapshot().Items[i].Requests, "observed": observed, "auto_located": t.Mode == "auto", "provider": datasetimages.Row{"id": p.ID, "name": p.Name, "model": p.Model}}
	if t.Mode != "whole" {
		detail["selection"] = sel
	}
	version, err := s.Library.Add(ctx, datasetimages.Candidate{DatasetID: ds, RunID: b.RequestID, AttemptID: uuid.NewString(), Base: base, PNG: png, Detail: detail, Risk: risk})
	if err != nil {
		return "", false, errors.Join(issue, err)
	}
	return version, risk, issue
}
