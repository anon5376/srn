namespace SrnBrowser.Core;

// Only a response for this top-level navigation can supply a new document's key.
public sealed class DocumentIdentity
{
    public ulong Navigation { get; private set; }
    public string? Target { get; private set; }
    public string? CommittedUrl { get; private set; }
    public string? VerifiedPeer { get; private set; }
    public bool Loaded { get; private set; }
    string? pendingPeer;
    bool awaitingCommit;

    public void Start(ulong navigation, string url)
    {
        Navigation = navigation;
        Target = WithoutFragment(url);
        pendingPeer = VerifiedPeer = CommittedUrl = null;
        Loaded = false;
        awaitingCommit = true;
    }

    public static string WithoutFragment(string url) => url.Split('#', 2)[0];

    public void Accept(ulong navigation, string url, string peer)
    {
        if (awaitingCommit && navigation == Navigation && Target == WithoutFragment(url)) pendingPeer = peer;
    }

    void Commit(string url)
    {
        VerifiedPeer = awaitingCommit && Target == WithoutFragment(url) ? pendingPeer : null;
        CommittedUrl = url;
        awaitingCommit = false;
        pendingPeer = null;
    }

    public void SourceChanged(string url, bool isNewDocument)
    {
        if (isNewDocument) Commit(url);
        else if (Uri.TryCreate(CommittedUrl, UriKind.Absolute, out var old) &&
            Uri.TryCreate(url, UriKind.Absolute, out var current) && old.Scheme == current.Scheme && old.Authority == current.Authority)
            CommittedUrl = url;
        else VerifiedPeer = CommittedUrl = null;
    }

    public void Complete(ulong navigation, string url, bool success)
    {
        if (navigation != Navigation) return;
        // A reload of the same URL can complete without SourceChanged.
        if (awaitingCommit) Commit(url);
        Loaded = success;
        if (!success || url != CommittedUrl) VerifiedPeer = CommittedUrl = null;
    }
}
