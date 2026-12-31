package apps

// SetStore gives a Daemon a store without starting it, for tests.
func (s *Daemon) SetStore(st *Store) { s.store = st }
