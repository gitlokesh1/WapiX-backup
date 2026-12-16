package engine

import (
	"context"
	"testing"
	"time"
)

// Regression test: ConnectContext ko diya
// ctx connection ki poori umar ka hai. Safal connect ke baad wo ctx
// cancel NAHI hona chahiye, warna socket QR aane se pehle band ho
// jaata hai aur har link "Could not connect" par rukta hai.
func TestConnectWithTimeoutKeepsConnCtxAlive(t *testing.T) {
	var connCtx context.Context
	var retained context.CancelFunc
	err := connectWithTimeout(context.Background(), func(ctx context.Context) error {
		connCtx = ctx
		return nil
	}, func(cancel context.CancelFunc) { retained = cancel })
	if err != nil {
		t.Fatalf("connect fail: %v", err)
	}
	if connCtx == nil {
		t.Fatal("connect ko ctx mila hi nahi")
	}
	select {
	case <-connCtx.Done():
		t.Fatal("safal connect ke baad connection ctx cancel ho gaya — socket mar jayega")
	case <-time.After(100 * time.Millisecond):
	}
	if retained == nil {
		t.Fatal("safal connect par cancel retain ko nahi mila")
	}
	retained()
	select {
	case <-connCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("retain wala cancel bulane par ctx band nahi hua")
	}
}

// Caller ruk jaaye to judne ki koshish bhi rukni chahiye aur
// connection ctx cancel hona chahiye.
func TestConnectWithTimeoutCallerCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan context.Context, 1)
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	err := connectWithTimeout(ctx, func(connCtx context.Context) error {
		started <- connCtx
		<-connCtx.Done()
		return connCtx.Err()
	}, nil)
	if err == nil {
		t.Fatal("caller cancel par error aana chahiye tha")
	}
	connCtx := <-started
	select {
	case <-connCtx.Done():
	default:
		t.Fatal("caller cancel par connection ctx cancel nahi hua")
	}
}
