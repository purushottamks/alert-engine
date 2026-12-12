// Package service manages the life cycle of rules.
package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"

	"alertengine/app/rule"
	"alertengine/app/rule/repository"
)

// ErrNotFound means the user has no rule with that ID.
var ErrNotFound = errors.New("rule not found")

// InvalidError is a problem with the rule the user sent.
type InvalidError struct{ Err error }

func (e InvalidError) Error() string { return e.Err.Error() }

// Store persists rules.
type Store interface {
	Insert(ctx context.Context, rec repository.Record) (int64, error)
	All(ctx context.Context) ([]repository.Record, error)
	Delete(ctx context.Context, id int64) error
}

// Watcher evaluates rules on ticks.
type Watcher interface {
	AddRule(ctx context.Context, r *rule.Rule) error
	RemoveRule(r *rule.Rule)
}

// Service keeps the compiled rules in memory, backed by the store.
type Service struct {
	store   Store
	watcher Watcher
	// Created is called after a rule was added.
	Created func(*rule.Rule)

	mu     sync.RWMutex
	rules  map[int64]*rule.Rule
	byUser map[string]map[int64]*rule.Rule
}

// New returns a service; call Restore before serving.
func New(store Store, watcher Watcher) *Service {
	return &Service{store: store, watcher: watcher, rules: map[int64]*rule.Rule{},
		byUser: map[string]map[int64]*rule.Rule{}, Created: func(*rule.Rule) {}}
}

// Restore loads the stored rules and starts watching them.
func (s *Service) Restore(ctx context.Context) error {
	records, err := s.store.All(ctx)
	if err != nil {
		return err
	}
	for _, rec := range records {
		r, err := rule.New(rec.UserID, rec.Name, rec.Symbols, rec.Condition)
		if err != nil {
			slog.Error("stored rule no longer compiles", "rule", rec.ID, "error", err)
			continue
		}
		r.ID = rec.ID
		if err := s.watcher.AddRule(ctx, r); err != nil {
			return fmt.Errorf("restore rule %d: %w", rec.ID, err)
		}
		s.put(r)
	}
	slog.Info("rules restored", "count", len(records))
	return nil
}

func (s *Service) put(r *rule.Rule) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rules[r.ID] = r
	if s.byUser[r.UserID] == nil {
		s.byUser[r.UserID] = map[int64]*rule.Rule{}
	}
	s.byUser[r.UserID][r.ID] = r
}

// Create validates, stores and starts watching a rule.
func (s *Service) Create(ctx context.Context, userID, name string, symbols []string, cond json.RawMessage) (*rule.Rule, error) {
	r, err := rule.New(userID, name, symbols, cond)
	if err != nil {
		return nil, InvalidError{err}
	}
	// A client that gives up must not leave a rule half created.
	ctx = context.WithoutCancel(ctx)
	r.ID, err = s.store.Insert(ctx, repository.Record{UserID: userID, Name: name, Symbols: r.Symbols, Condition: cond})
	if err != nil {
		return nil, err
	}
	if err := s.watcher.AddRule(ctx, r); err != nil {
		s.watcher.RemoveRule(r)
		return nil, errors.Join(err, s.store.Delete(ctx, r.ID))
	}
	s.put(r)
	s.Created(r)
	return r, nil
}

// Get returns a rule of the user.
func (s *Service) Get(userID string, id int64) (*rule.Rule, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if r := s.rules[id]; r != nil && r.UserID == userID {
		return r, nil
	}
	return nil, ErrNotFound
}

// List returns the rules of a user, oldest first.
func (s *Service) List(userID string) []*rule.Rule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return byID(slices.Collect(maps.Values(s.byUser[userID])))
}

// Daily returns the rules driven by daily data.
func (s *Service) Daily() []*rule.Rule {
	return s.filter(func(r *rule.Rule) bool { return r.Kind == rule.KindDaily })
}

func (s *Service) filter(keep func(*rule.Rule) bool) []*rule.Rule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*rule.Rule
	for _, r := range s.rules {
		if keep(r) {
			out = append(out, r)
		}
	}
	return byID(out)
}

func byID(rules []*rule.Rule) []*rule.Rule {
	slices.SortFunc(rules, func(a, b *rule.Rule) int { return cmp.Compare(a.ID, b.ID) })
	return rules
}

// News returns the rules about press releases.
func (s *Service) News() []*rule.Rule {
	return s.filter(func(r *rule.Rule) bool { return r.Kind == rule.KindNews })
}

// Delete stops watching and removes a rule of the user.
func (s *Service) Delete(ctx context.Context, userID string, id int64) error {
	r, err := s.Get(userID, id)
	if err != nil {
		return err
	}
	if err := s.store.Delete(context.WithoutCancel(ctx), id); err != nil {
		return err
	}
	s.watcher.RemoveRule(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rules, id)
	delete(s.byUser[userID], id)
	if len(s.byUser[userID]) == 0 {
		delete(s.byUser, userID)
	}
	return nil
}
