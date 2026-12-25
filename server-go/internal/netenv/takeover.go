package netenv

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"
)

const TakeoverReason = "本机网络被其他软件接管（常见于加速器或代理软件的 TUN 虚拟网卡模式），为避免误判已暂停相关动作，关闭 TUN 后会自动继续"

var takeover = &takeoverProbe{lookup: net.DefaultResolver.LookupNetIP, now: time.Now}
var fakeNetwork = netip.MustParsePrefix("198.18.0.0/16")

type takeoverCall struct {
	done     chan struct{}
	value    bool
	canceled bool
}

type takeoverProbe struct {
	mu       sync.Mutex
	lookup   func(context.Context, string, string) ([]netip.Addr, error)
	now      func() time.Time
	at       time.Time
	value    bool
	inflight *takeoverCall
}

func NetworkTakenOver(ctx context.Context) bool {
	return takeover.takenOver(ctx)
}

func ResetTakeoverForTest(lookup func(context.Context, string, string) ([]netip.Addr, error)) func() {
	takeover.mu.Lock()
	origLookup := takeover.lookup
	origAt := takeover.at
	origValue := takeover.value
	if lookup != nil {
		takeover.lookup = lookup
	} else {
		takeover.lookup = net.DefaultResolver.LookupNetIP
	}
	takeover.at = time.Time{}
	takeover.value = false
	takeover.inflight = nil
	takeover.mu.Unlock()
	return func() {
		takeover.mu.Lock()
		takeover.lookup = origLookup
		takeover.at = origAt
		takeover.value = origValue
		takeover.inflight = nil
		takeover.mu.Unlock()
	}
}

func (p *takeoverProbe) takenOver(ctx context.Context) bool {
	for {
		if ctx.Err() != nil {
			return false
		}
		p.mu.Lock()
		if ctx.Err() != nil {
			p.mu.Unlock()
			return false
		}
		now := p.now()
		if !p.at.IsZero() && now.Sub(p.at) < 5*time.Second {
			val := p.value
			p.mu.Unlock()
			return val
		}
		if call := p.inflight; call != nil {
			p.mu.Unlock()
			select {
			case <-ctx.Done():
				return false
			case <-call.done:
			}
			if call.canceled {
				continue
			}
			return call.value
		}
		call := &takeoverCall{done: make(chan struct{})}
		p.inflight = call
		lookup := p.lookup
		nowFn := p.now
		p.mu.Unlock()

		var val, canceled bool
		func() {
			defer func() {
				if r := recover(); r != nil {
					p.mu.Lock()
					if p.inflight == call {
						p.inflight = nil
					}
					call.canceled = true
					close(call.done)
					p.mu.Unlock()
					panic(r)
				}
			}()
			query, cancel := context.WithTimeout(ctx, 2*time.Second)
			addresses, err := lookup(query, "ip", "www.baidu.com")
			cancel()
			if ctx.Err() != nil {
				canceled = true
			} else if err == nil {
				for _, addr := range addresses {
					if fakeNetwork.Contains(addr.Unmap()) {
						val = true
						break
					}
				}
			}
			p.mu.Lock()
			// DNS 暂不可用不能作为接管已解除的证据。
			if err != nil || len(addresses) == 0 {
				val = p.value
			}
			if !canceled && p.inflight == call {
				p.at, p.value = nowFn(), val
			}
			if p.inflight == call {
				p.inflight = nil
			}
			call.value = val
			call.canceled = canceled
			close(call.done)
			p.mu.Unlock()
		}()
		if canceled {
			return false
		}
		return val
	}
}
