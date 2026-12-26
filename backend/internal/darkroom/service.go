// Package darkroom owns explicit, dataset-scoped image generation and review.
package darkroom

import (
	"context"
	"fmt"
	"maps"
	"sync"

	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/imageedit"
)

type operation struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type Service struct {
	Gateway  *aigateway.Gateway
	Library  *datasetimages.Library
	Datasets *datasets.Service
	mu       sync.Mutex
	active   map[[2]string]*operation
	closed   bool
	copyDir  string
	copies   map[string]*externalCopy
	runs     map[string]*run
}

func New(g *aigateway.Gateway, l *datasetimages.Library, d *datasets.Service) *Service {
	dir := copyRoot(l.SettingsDir)
	reclaimCopies(dir)
	return &Service{runs: make(map[string]*run), copies: make(map[string]*externalCopy), copyDir: dir, Gateway: g, Library: l, Datasets: d, active: make(map[[2]string]*operation)}
}

func (s *Service) begin(ctx context.Context, key [2]string) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for other := range s.active {
		if other[0] == key[0] && (other[1] == "" || key[1] == "") {
			return nil, nil, &aigateway.Failure{Code: "image_edit_busy"}
		}
	}
	if _, ok := s.active[key]; ok || s.closed || len(s.active) >= 2 {
		return nil, nil, &aigateway.Failure{Code: "image_edit_busy"}
	}
	ctx, cancel := context.WithCancel(ctx)
	op := &operation{cancel: cancel, done: make(chan struct{})}
	s.active[key] = op
	return ctx, func() {
		cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.active, key)
		close(op.done)
	}, nil
}

func (s *Service) cancel(ctx context.Context, dataset string) error {
	s.mu.Lock()
	if dataset == "" {
		s.closed = true
	}
	var wait []chan struct{}
	for key, op := range s.active {
		if dataset == "" || key[0] == dataset {
			op.cancel()
			wait = append(wait, op.done)
		}
	}
	s.mu.Unlock()
	for _, done := range wait {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.closeCopies(dataset, "", "")
}

func (s *Service) CancelDataset(ctx context.Context, dataset string) error {
	return s.cancel(ctx, dataset)
}
func (s *Service) Stop(ctx context.Context) error { return s.cancel(ctx, "") }

func prepare(raw []byte, p aigateway.Profile, prompt, mode string, sel imageedit.Selection, padding int) (*imageedit.Frame, aigateway.Request, error) {
	const role = "edit"
	var req aigateway.Request
	// Limit each round to one result even when a retained service
	// profile used multiple outputs or layered/sequential generation.
	p.Parameters = maps.Clone(p.Parameters)
	for _, k := range []string{"n", "layer_decomposition", "layer_decomposition_options", "sequential_image_generation", "sequential_image_generation_options"} {
		delete(p.Parameters, k)
	}
	params, err := p.ParametersFor(role, 1)
	if err != nil {
		return nil, req, err
	}
	w, h := aigateway.Dimensions(aigateway.Text(params["size"]))
	if w == 0 {
		w, h = aigateway.Dimensions(aigateway.Text(params["image_size"]))
	}
	if ratio := aigateway.Text(params["aspect_ratio"]); w == 0 && ratio != "" {
		var a, b int
		if _, err := fmt.Sscanf(ratio, "%d:%d", &a, &b); err == nil && a > 0 && b > 0 && a <= 32 && b <= 32 {
			w, h = a*128, b*128
		}
	}
	options := imageedit.Options{Mode: mode, ContextPadding: padding, Selection: sel, TargetWidth: w, TargetHeight: h}
	if aigateway.Preset(p.Preset).Family == "seedream" {
		options.MinPixels, options.MaxRatio = 512*512, 16
	}
	frame, err := imageedit.Prepare(raw, options)
	if err != nil {
		return nil, req, err
	}
	if frame.Hint != "" {
		prompt += "\n" + frame.Hint
	}
	req, err = p.Build(aigateway.Input{Role: role, Prompt: prompt, Images: [][]byte{frame.ImagePNG}, Mask: frame.MaskPNG, MaskMode: mode})
	return frame, req, err
}
