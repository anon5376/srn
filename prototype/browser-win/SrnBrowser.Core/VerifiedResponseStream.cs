namespace SrnBrowser.Core;

// WebView2 reads after the event deferral completes and may omit Dispose.
// Drop the backing array before returning its budget to other requests.
internal sealed class VerifiedResponseStream : Stream
{
    readonly object sync = new();
    readonly Timer expiry;
    readonly long length;
    MemoryStream? content;
    bool ended;

    internal VerifiedResponseStream(byte[] payload, TimeSpan lifetime)
    {
        length = payload.LongLength;
        content = new MemoryStream(payload, writable: false);
        expiry = new Timer(_ => Dispose(), null, Timeout.InfiniteTimeSpan, Timeout.InfiniteTimeSpan);
        expiry.Change(lifetime, Timeout.InfiniteTimeSpan);
    }

    MemoryStream Content => content ?? throw new ObjectDisposedException(nameof(VerifiedResponseStream));
    public override bool CanRead { get { lock (sync) return content != null || ended; } }
    public override bool CanSeek { get { lock (sync) return content != null; } }
    public override bool CanWrite => false;
    public override long Length => length;
    public override long Position
    {
        get { lock (sync) return ended ? length : Content.Position; }
        set { lock (sync) Content.Position = value; }
    }
    public override long Seek(long offset, SeekOrigin origin) { lock (sync) return Content.Seek(offset, origin); }
    public override void Flush() { }
    public override void SetLength(long value) => throw new NotSupportedException();
    public override void Write(byte[] buffer, int offset, int count) => throw new NotSupportedException();

    public override int Read(byte[] buffer, int offset, int count) => Read(buffer.AsSpan(offset, count));
    public override int Read(Span<byte> buffer)
    {
        lock (sync)
        {
            if (ended) return 0;
            int read = Content.Read(buffer);
            if (read == 0 && !buffer.IsEmpty)
            {
                ended = true;
                Release();
            }
            return read;
        }
    }

    void Release()
    {
        if (content == null) return;
        content.Dispose();
        content = null;
        expiry.Dispose();
        Bridge.ReleaseResponseBytes(length);
    }

    protected override void Dispose(bool disposing)
    {
        if (disposing) lock (sync) Release();
        base.Dispose(disposing);
    }
}
