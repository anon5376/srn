package web

import (
	"bufio"
	"context"
	"errors"
	"io"
)

// Bound the number of concurrent network lookups for signed exchanges.
var lookupSlots = make(chan struct{}, 64)

func awaitLookup[K, T any](ctx context.Context, key K, lookup func(context.Context, K) (T, error)) (T, error) {
	if ctx.Done() == nil {
		return lookup(ctx, key)
	}
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	select {
	case lookupSlots <- struct{}{}:
	default:
		return zero, errors.New("bridge: resolver busy")
	}
	defer func() { <-lookupSlots }()
	value, err := lookup(ctx, key)
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	return value, err
}

// One reader owns the authenticated socket, including while the resolver or
// peer is busy. Only the declared body is queued for the peer. Reading the
// following byte detects disconnect (or an invalid second request).
type signedUpload chan []byte

var uploadSlots = make(chan struct{}, signedBudget/signedBlockSize)

func watchSignedClient(ctx context.Context, cancel context.CancelFunc, r *bufio.Reader, n int64) signedUpload {
	blocks := int64(0)
	if n > 0 {
		blocks = 1 + (n-1)/signedBlockSize
	}
	upload := make(signedUpload, min(blocks, int64(cap(uploadSlots))))
	go func() {
		defer cancel()
		// Close the queue before watching for disconnect so a completed
		// upload does not leave the forwarding goroutine waiting for EOF.
		func() {
			defer close(upload)
			for n > 0 && ctx.Err() == nil {
				select {
				case uploadSlots <- struct{}{}:
				default:
					return
				}
				block := make([]byte, min(n, int64(signedBlockSize)))
				if _, err := io.ReadFull(r, block); err != nil {
					<-uploadSlots
					return
				}
				upload <- block
				n -= int64(len(block))
			}
		}()
		if n == 0 && ctx.Err() == nil {
			r.ReadByte()
		}
	}()
	return upload
}

func (u signedUpload) writeTo(w io.Writer) {
	for b := range u {
		_, err := w.Write(b)
		<-uploadSlots
		if err != nil {
			return
		}
	}
}

func (u signedUpload) discard() {
	for range u {
		<-uploadSlots
	}
}
