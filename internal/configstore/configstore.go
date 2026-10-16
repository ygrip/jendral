package configstore

import (
	"github.com/ygrip/jendral/internal/orgconfig"
	"sync/atomic"
)

type Snapshot struct {
	Generation uint64
	Config     orgconfig.File
	Path       string
}
type Store struct{ value atomic.Pointer[Snapshot] }

func New(config orgconfig.File, path string) *Store {
	s := &Store{}
	s.value.Store(&Snapshot{Generation: 1, Config: config, Path: path})
	return s
}
func (s *Store) Load() *Snapshot { return s.value.Load() }
func (s *Store) Reload() error {
	current := s.Load()
	config, path, err := orgconfig.LoadFrom(current.Path)
	if err != nil {
		return err
	}
	s.value.Store(&Snapshot{Generation: current.Generation + 1, Config: config, Path: path})
	return nil
}
