namespace SrnBrowser.Core;

public sealed class PeerChangedException(string name, string previous, string current)
    : IOException($"The server key for {name} changed. Previously {previous}. Now {current}.");

internal sealed class PeerPins(string directory)
{
    // Callers pass only validated SRN names. Prefix to avoid Windows device filenames.
    string PathFor(string name) => Path.Combine(directory, "peer-" + name);

    public string? Lookup(string name)
    {
        try
        {
            string peer = File.ReadAllText(PathFor(name));
            if (!SrnAddress.Raw(peer)) throw new InvalidDataException("The saved SRN peer key is invalid.");
            return peer;
        }
        catch (FileNotFoundException) { return null; }
        catch (DirectoryNotFoundException) { return null; }
    }

    public void Accept(string name, string peer)
    {
        string? saved = Lookup(name);
        if (saved == null)
        {
            Directory.CreateDirectory(directory);
            string temporary = Path.Combine(directory, Guid.NewGuid().ToString("N") + ".tmp");
            try
            {
                File.WriteAllText(temporary, peer);
                try { File.Move(temporary, PathFor(name), overwrite: false); }
                catch (IOException) when (File.Exists(PathFor(name))) { }
                saved = Lookup(name) ?? throw new IOException("Could not save the SRN peer key.");
            }
            finally { File.Delete(temporary); }
        }
        if (saved != peer) throw new PeerChangedException(name, saved, peer);
    }
}
