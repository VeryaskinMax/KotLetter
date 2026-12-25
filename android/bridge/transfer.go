package bridge

import (
	"context"
	"errors"
	"sync"

	"kotletter/transfer"
)

// Only initialized by the isolated copy made by tests/build-fixture.sh.
var allowTransferFixture bool

// Pairing lives for one scan. Cancel may race with either blocking call.
type Pairing struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	network string
	started bool
	client  *transfer.Client
	offer   *transfer.Client
}

func NewPairing() *Pairing {
	ctx, cancel := context.WithCancel(context.Background())
	return &Pairing{ctx: ctx, cancel: cancel}
}

func (p *Pairing) SetNetwork(prefix string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started {
		p.network = prefix
	}
}

func (p *Pairing) Connect(qr string, testLoopback bool) (string, error) {
	p.mu.Lock()
	if p.started || p.ctx == nil {
		p.mu.Unlock()
		return "", errors.New("busy")
	}
	p.started = true
	network := p.network
	p.mu.Unlock()
	client, err := transfer.Dial(p.ctx, qr, network, allowTransferFixture && testLoopback)
	if err != nil {
		p.Cancel()
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		return "", errors.New("cancelled")
	}
	p.client = client
	return client.Code, nil
}

func (p *Pairing) Receive() ([]byte, error) {
	p.mu.Lock()
	client := p.client
	p.client = nil
	p.mu.Unlock()
	if client == nil {
		return nil, errors.New("busy")
	}
	data, err := client.Receive()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		return nil, errors.New("cancelled")
	}
	if err == nil && client.HasOffer() {
		p.offer = client
	} else {
		p.cancel()
	}
	return data, err
}

func (p *Pairing) RequestPasswords(refs string) ([]byte, error) {
	p.mu.Lock()
	client := p.offer
	p.offer = nil
	p.mu.Unlock()
	if client == nil {
		return nil, errors.New("busy")
	}
	defer p.Cancel()
	return client.RequestPasswords(refs)
}

func (p *Pairing) Cancel() {
	if p.cancel != nil {
		p.cancel()
	}
}
