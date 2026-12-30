package backend

import (
	"sync"
	"time"
)

const (
	collectInterval = time.Minute
	collectMaxDelay = 30 * time.Minute // upper limit for retries after errors
)

// CollectTarget is the setting for new recipients as the UI shows it.
type CollectTarget struct {
	AddressbookID string `json:"addressbookId"` // "" = local only
	Pending       int    `json:"pending"`       // collected contacts not on the server yet
	LastError     string `json:"lastError"`     // why the last attempt failed, "" if it did not
}

// collector runs API.moveCollected in the background. It polls the shared
// database because the detached composer is a separate process: it stores
// recipients there but cannot notify this one.
type collector struct {
	api     *API
	enabled func() bool
	emit    EventEmitter
	wakeCh  chan struct{}

	mu      sync.Mutex
	lastErr string
}

func newCollector(api *API, enabled func() bool, emit EventEmitter) *collector {
	return &collector{api: api, enabled: enabled, emit: emit, wakeCh: make(chan struct{}, 1)}
}

func (c *collector) start() { go c.loop() }

// wake starts an attempt right away, e.g. after the setting changed.
func (c *collector) wake() {
	select {
	case c.wakeCh <- struct{}{}:
	default: // one is already waiting
	}
}

func (c *collector) loop() {
	delay := collectInterval
	for {
		delay = nextCollectDelay(delay, c.runOnce())
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-c.wakeCh:
			timer.Stop()
			delay = collectInterval
		}
	}
}

// nextCollectDelay doubles the pause after an error, up to collectMaxDelay.
func nextCollectDelay(current time.Duration, err error) time.Duration {
	if err == nil {
		return collectInterval
	}
	return min(current*2, collectMaxDelay)
}

func (c *collector) runOnce() error {
	if !c.enabled() {
		return nil
	}
	moved, err := c.api.moveCollected()
	c.setLastError(err)
	if moved > 0 && c.emit != nil {
		c.emit("contacts:changed", map[string]string{})
	}
	return err
}

func (c *collector) setLastError(err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	c.mu.Lock()
	changed := c.lastErr != msg
	c.lastErr = msg
	c.mu.Unlock()

	if !changed || msg == "" || c.api.core == nil {
		return
	}
	if log := c.api.core.Log(); log != nil {
		log.Warn("contacts: new recipients stay local for now: " + msg)
	}
}

func (c *collector) target() (CollectTarget, error) {
	cfg, err := c.api.collectConfig()
	if err != nil {
		return CollectTarget{}, err
	}
	if cfg.addressbookID == "" {
		return CollectTarget{}, nil
	}
	ids, err := c.api.pendingCollected(cfg)
	if err != nil {
		return CollectTarget{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return CollectTarget{AddressbookID: cfg.addressbookID, Pending: len(ids), LastError: c.lastErr}, nil
}
