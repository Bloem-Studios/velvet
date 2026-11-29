package application

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// lifetimes is the one record of what startup started. Each step starts one
// component and registers its stop in the same call; a failed startup and
// Application.Close both stop the registered components in exactly the
// reverse of their start order, so construction and shutdown cannot drift.
type lifetimes struct {
	mu      sync.Mutex
	started []lifetime
	// observe is a test seam: start consults it before each step and stop
	// reports each stopped step.
	observe lifetimeObserver
}

type lifetime struct {
	name string
	stop func() error
}

type lifetimeObserver struct {
	starting func(name string) error
	stopped  func(name string)
}

// start runs open as the named step. When open succeeds, stop is registered
// for its component before start returns; when it fails nothing is
// registered, and the caller's unwind stops every earlier step.
func start[T any](life *lifetimes, name string, open func() (T, error), stop func(T) error) (T, error) {
	var component T
	if life.observe.starting != nil {
		if err := life.observe.starting(name); err != nil {
			return component, fmt.Errorf("start %s: %w", name, err)
		}
	}
	component, err := open()
	if err != nil {
		return component, err
	}
	life.mu.Lock()
	life.started = append(life.started, lifetime{name: name, stop: func() error { return stop(component) }})
	life.mu.Unlock()
	return component, nil
}

// run starts a component whose start cannot fail and registers its stop.
func (life *lifetimes) run(name string, begin func(), stop func() error) error {
	_, err := start(life, name, func() (struct{}, error) {
		begin()
		return struct{}{}, nil
	}, func(struct{}) error { return stop() })
	return err
}

// loop starts a background loop that calls tick immediately and then every
// interval, and registers a stop that cancels it and waits for it to exit.
func (life *lifetimes) loop(name string, interval time.Duration, tick func(context.Context)) error {
	ctx, cancel := context.WithCancel(context.Background())
	exited := make(chan struct{})
	err := life.run(name, func() {
		go func() {
			defer close(exited)
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				tick(ctx)
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}, func() error {
		cancel()
		<-exited
		return nil
	})
	if err != nil {
		cancel()
	}
	return err
}

// stop stops every started component in reverse start order, continuing past
// failures, and reports them all. A second stop has nothing left to stop.
func (life *lifetimes) stop() error {
	life.mu.Lock()
	started := life.started
	life.started = nil
	life.mu.Unlock()
	var failures []error
	for index := len(started) - 1; index >= 0; index-- {
		step := started[index]
		if err := step.stop(); err != nil {
			failures = append(failures, fmt.Errorf("stop %s: %w", step.name, err))
		}
		if life.observe.stopped != nil {
			life.observe.stopped(step.name)
		}
	}
	return errors.Join(failures...)
}
