package config

import "sync"

// Runtime ist die synchronisierte, effektive Laufzeit-Konfiguration.
// Die config.yaml selbst bleibt immutable; Admin-Overlay-Aenderungen
// gehen ausschliesslich ueber ApplySetting in diese Fassade.
type Runtime struct {
	mu  sync.RWMutex
	cfg Config
}

// NewRuntime uebernimmt die initiale Config als eigenen Wert.
func NewRuntime(c *Config) *Runtime {
	return &Runtime{cfg: cloneConfig(*c)}
}

// cloneConfig kopiert auch die wenigen Listenfelder. Dadurch ist ein
// Snapshot wirklich unabhaengig und nicht nur eine flache struct-Kopie.
func cloneConfig(c Config) Config {
	c.Calendar.Admins = append([]string(nil), c.Calendar.Admins...)
	c.Calendar.Planners = append([]string(nil), c.Calendar.Planners...)
	return c
}

// Snapshot liefert eine konsistente Arbeitskopie fuer eine Operation.
func (r *Runtime) Snapshot() Config {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return cloneConfig(r.cfg)
}

// SettingUpdate = ein effektiver Overlay-Wert.
type SettingUpdate struct {
	Key   string
	Value string
}

// ApplySetting aendert genau einen effektiven Wert unter Schreiblock.
func (r *Runtime) ApplySetting(key, val string) {
	r.ApplySettings([]SettingUpdate{{Key: key, Value: val}})
}

// ApplySettings publiziert mehrere effektive Werte atomar: Leser sehen
// entweder den kompletten alten oder den kompletten neuen Satz.
func (r *Runtime) ApplySettings(updates []SettingUpdate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range updates {
		r.cfg.applySetting(u.Key, u.Value)
	}
}

// IsAdmin prueft Rechte auf einem konsistenten Snapshot.
func (r *Runtime) IsAdmin(cldbid string, clientSgs []string) bool {
	return r.Snapshot().IsAdmin(cldbid, clientSgs)
}

// IsPlanner prueft Planer-Rechte auf einem konsistenten Snapshot.
func (r *Runtime) IsPlanner(cldbid string, clientSgs []string) bool {
	return r.Snapshot().IsPlanner(cldbid, clientSgs)
}
