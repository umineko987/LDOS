package main

import (
	"context"
	"path/filepath"
	"time"

	"ldos/backend/internal/config"
	"ldos/backend/internal/credentials"
	"ldos/backend/internal/gallery"
	"ldos/backend/internal/network"
	"ldos/backend/internal/scheduler"
	"ldos/backend/internal/store"
	"ldos/backend/internal/tasks"
)

type taskRuntime struct {
	service   *tasks.Service
	scheduler *scheduler.Scheduler
	runner    *gallery.Runner
	grace     time.Duration
}

func newTaskRuntime(settings config.Settings, db *store.Store, proxy scheduler.ProxyPool) (*taskRuntime, error) {
	runner, err := gallery.NewNative(gallery.Settings{
		CacheFile:       settings.Gallery.CacheFile,
		MaxLogLineChars: settings.Gallery.MaxLogLineChars, ForbiddenArgs: settings.Gallery.ForbiddenArgs,
		OutputRoots: settings.AllowedOutputRoots,
	})
	if err != nil {
		return nil, err
	}
	vault, err := credentials.New(filepath.Join(settings.AllowedCookieRoots[0], "managed"))
	if err != nil {
		return nil, err
	}
	db.SetMaxLogsPerTask(settings.Scheduler.MaxLogsPerTask)
	validator := network.URLValidator{AllowPrivate: settings.Server.AllowPrivateTargets}
	control, err := scheduler.New(db, scheduler.Dependencies{
		Runner: scheduler.GalleryRunner{Runner: runner, ValidateURL: func(ctx context.Context, target, endpoint string) error {
			if endpoint == "" {
				_, err := validator.ValidateDirect(ctx, target)
				return err
			}
			_, err := validator.ValidateProxy(ctx, target, endpoint)
			return err
		}}, Proxy: proxy,
		ValidateCredentials: vault.Available, InvalidateCredentials: vault.Invalidate,
	}, settings.Scheduler.RuntimeSettings())
	if err != nil {
		return nil, err
	}
	service, err := tasks.New(db, tasks.Dependencies{
		Control: control, ValidateArgs: runner.ValidateArgs, ValidateNativeOptions: gallery.ValidateNativeOptions,
		Resolve: func(ctx context.Context, value string) (tasks.SiteInfo, error) {
			info, err := runner.Resolve(ctx, value)
			return tasks.SiteInfo{Site: info.Site, Subcategory: info.Subcategory, Extractor: info.Extractor, Supported: info.Supported, Host: info.Host}, err
		},
		Credentials: func(ctx context.Context, site string) (tasks.Credentials, error) {
			cookies, err := vault.CookiesFor(ctx, site)
			return tasks.Credentials{CookiesFile: cookies}, err
		},
	}, tasks.Config{
		RuntimeDir: settings.RuntimeDir, ProjectDir: settings.ProjectDir, OutputRoot: settings.DefaultOutputRoot,
		AllowedOutputRoots: settings.AllowedOutputRoots, AllowedConfigRoots: settings.AllowedConfigRoots, AllowedCookieRoots: settings.AllowedCookieRoots,
		AllowPrivateTargets: settings.Server.AllowPrivateTargets, StrictTargetDNS: settings.Server.StrictTargetDNS, DefaultPolicy: settings.DefaultSitePolicy,
	})
	if err != nil {
		return nil, err
	}
	return &taskRuntime{service: service, scheduler: control, runner: runner, grace: settings.Scheduler.RuntimeSettings().ShutdownGrace}, nil
}

func (t *taskRuntime) stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), t.grace)
	defer cancel()
	err := t.scheduler.Stop(ctx)
	// Drain in-flight downloads before closing storage, even after a scheduler timeout.
	t.runner.StopAll()
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), t.grace)
		defer cancel()
		err = t.scheduler.Stop(ctx)
	}
	return err
}
