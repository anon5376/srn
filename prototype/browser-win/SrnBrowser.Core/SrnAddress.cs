using System.Text.RegularExpressions;

namespace SrnBrowser.Core;

public static class SrnAddress
{
    // WebKit loads the start document with a nil base URL. Windows gives it a local address.
    public const string StartUrl = "srn://start.self/";
    const string Alphabet = "abcdefghijklmnopqrstuvwxyz234567";
    static readonly Dictionary<string, string> Aliases = new()
    {
        ["main.site"] = "xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a",
        ["post.site"] = "xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a",
        ["notes.site"] = "fmmh6wc6om52rpk57nansdzed5w2ovsx62vg225kutmnpfs6a7oa",
        ["app.site"] = "kejhafexq4q7dg6ll7swtbldwkegblpvaitj4kiz477ci3xjqfea",
        ["blog.post.site"] = "blog.post"
    };

    internal static string BridgeHost(string host) => Aliases.GetValueOrDefault(host, host);
    public static bool IsSrn(string url) => url.StartsWith("srn:", StringComparison.OrdinalIgnoreCase);
    public static bool IsSelf(string host) => host.Equals("self", StringComparison.OrdinalIgnoreCase)
        || host.EndsWith(".self", StringComparison.OrdinalIgnoreCase);

    static bool Tier(string host) => host.Contains('.') && host.Split('.')[^1] is "agent" or "site" or "box" or "svc";
    internal static bool Raw(string host) => host.Length == 52 && host.All(Alphabet.Contains);

    static bool ValidLabel(string label) => label.Length is >= 1 and <= 63 && label[0] != '-' && label[^1] != '-'
        && label.All(c => c is >= 'a' and <= 'z' or >= '0' and <= '9' or '-');

    internal static bool ValidName(string host)
    {
        var labels = host.Split('.');
        string last = labels[^1];
        return host.Length <= 200 && labels.Length <= 4 && labels.All(l => ValidLabel(l) && !l.StartsWith("xn--"))
            && last is not ("self" or "srn") && !Raw(host) && !last.All(char.IsAsciiDigit)
            && !(last.StartsWith("0x") && last[2..].All(char.IsAsciiHexDigit));
    }

    static string? CanonicalId(string host)
    {
        host = host.ToLowerInvariant();
        if (host.EndsWith(".srn")) host = host[..^4];
        if (Raw(host)) return host[..^1] + Alphabet[Alphabet.IndexOf(host[^1]) & 16];
        if (host.Length != 64 || !host.All(char.IsAsciiHexDigit)) return null;
        byte[] bytes = Convert.FromHexString(host);
        var chars = new System.Text.StringBuilder(52);
        int bits = 0, buffer = 0;
        foreach (byte b in bytes)
        {
            buffer = (buffer << 8) | b;
            bits += 8;
            while (bits >= 5)
            {
                bits -= 5;
                chars.Append(Alphabet[(buffer >> bits) & 31]);
            }
        }
        return chars.Append(Alphabet[(buffer << (5 - bits)) & 31]).ToString();
    }

    private static (string Host, string PathQuery)? Parts(string url)
    {
        if (!url.StartsWith("srn://", StringComparison.Ordinal)) return null;
        string rest = url[6..].Split('#', 2)[0];
        if (rest.Any(c => c < '!' || c > '~' || c == '\\')) return null;
        int end = rest.IndexOfAny(['/', '?']);
        string auth = end < 0 ? rest : rest[..end];
        string path = end < 0 ? "/" : rest[end..];
        if (path.StartsWith('?')) path = "/" + path;
        if (auth.IndexOfAny(['@', ':', '%']) >= 0 || auth.Length == 0) return null;
        return (auth, path);
    }

    public static bool IsLocalPage(string url) => Parts(url) is { } address &&
        IsSelf(address.Host) && address.Host.Split('.').All(ValidLabel);

    public static (string Host, string PathQuery)? ParseSrn(string url)
    {
        if (Parts(url) is not { } address) return null;
        var (host, path) = address;
        string? id = CanonicalId(host);
        if (IsSelf(host) || host.EndsWith(".self.srn", StringComparison.OrdinalIgnoreCase)
            || host.Equals("self.srn", StringComparison.OrdinalIgnoreCase)) return null;
        if (id == null && !ValidName(host)) return null;
        return (id ?? host, path);
    }

    public static string Display(string url)
    {
        bool srn = url.StartsWith("srn://", StringComparison.Ordinal);
        if (!srn && !url.StartsWith("https://", StringComparison.OrdinalIgnoreCase)) return url;
        string tail = url[(srn ? 6 : 8)..];
        if (tail.EndsWith('/') && tail[..^1].IndexOfAny(srn ? ['/'] : ['/', '?', '#']) < 0) tail = tail[..^1];
        if (srn && ToUrl(tail) != url) return url;
        if (!srn && (ToUrl(tail) != url ||
            Uri.TryCreate(url, UriKind.Absolute, out var web) && !web.IdnHost.Contains('.'))) return "https://" + tail;
        return tail;
    }

    public static string AddressBarUrl(string input)
    {
        string text = input.Trim();
        string url = ToUrl(text);
        if (url.Length != 0 || text.Length == 0 || text.Any(char.IsControl)) return url;
        if (text[0] is '~' or '.' || text.IndexOfAny(['/', '\\', ':', '@', '。', '．', '｡']) >= 0) return "";
        var words = text.Split((char[]?)null, 2, StringSplitOptions.RemoveEmptyEntries);
        if (words.Length < 2 || words[0].Contains('.') || words[0].Equals("localhost", StringComparison.OrdinalIgnoreCase)) return "";
        return "srn://search/?q=" + Uri.EscapeDataString(text);
    }

    public static string ToUrl(string input)
    {
        string text = input.Trim();
        if (text.Length == 0 || text.Any(c => char.IsWhiteSpace(c) || char.IsControl(c) || c == '\\')) return "";
        if (text.StartsWith("http://", StringComparison.OrdinalIgnoreCase) || text.StartsWith("https://", StringComparison.OrdinalIgnoreCase))
        {
            if (!Uri.TryCreate(text, UriKind.Absolute, out var web) || web.Host.Length == 0) return "";
            if (web.Scheme == "http") return new UriBuilder(web) { Scheme = "https", Port = web.IsDefaultPort ? -1 : web.Port }.Uri.AbsoluteUri;
            return web.AbsoluteUri;
        }
        bool explicitSrn = text.StartsWith("srn://", StringComparison.OrdinalIgnoreCase);
        string address = explicitSrn ? text[6..] : text;
        int end = address.IndexOfAny(['/', '?', '#']);
        string host = (end < 0 ? address : address[..end]).ToLowerInvariant();
        string path = end < 0 ? "/" : address[end..];
        if (path[0] != '/') path = "/" + path;
        string srn = "srn://" + host + path;
        bool srnHost = CanonicalId(host) != null || Tier(host) || host == "blog.post"
            || (!host.Contains('.') && host != "localhost" && ValidName(host));
        if (explicitSrn || srnHost || IsSelf(host))
            return ParseSrn(srn) != null || IsLocalPage(srn) ? srn : "";
        if (host.Contains('@') || !Uri.TryCreate("https://" + host + path, UriKind.Absolute, out var uri)) return "";
        string dns = uri.IdnHost.TrimEnd('.').ToLowerInvariant();
        bool port = host.LastIndexOf(':') > host.LastIndexOf(']');
        if (port && (host[(host.LastIndexOf(':') + 1)..] is not { Length: > 0 } p || !p.All(char.IsAsciiDigit)
            || dns is "srn" or "http" or "https" or "mailto" or "tel" or "javascript" or "file" or "about" or "data" or "ftp" or "blob")) return "";
        if (uri.HostNameType == UriHostNameType.IPv4 && !Regex.IsMatch(host.Split(':')[0], @"\A[0-9]+(?:\.[0-9]+){3}\z")) return "";
        if (uri.HostNameType is not (UriHostNameType.IPv4 or UriHostNameType.IPv6) && dns != "localhost")
        {
            var labels = dns.Split('.');
            string last = labels[^1];
            if (dns.Length > 253 || (!port && labels.Length < 2) || !labels.All(ValidLabel)
                || !(last.All(char.IsAsciiLetter) || last.StartsWith("xn--") || port && !last.All(char.IsAsciiDigit))) return "";
        }
        return new UriBuilder(uri) { Host = uri.IdnHost }.Uri.AbsoluteUri;
    }
}
