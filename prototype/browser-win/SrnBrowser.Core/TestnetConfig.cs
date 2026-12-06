namespace SrnBrowser.Core;

public static class TestnetConfig
{
    public static (string Seed, string SeedId) Load(string? path)
    {
        string seed = "129.203.158.81:47100";
        string id = "fce1fd0089c849b38ea5f51b6c3df5d84e37b77eb16bb35294928fe8d678cc7b";
        if (path != null && File.Exists(path))
        {
            foreach (string line in File.ReadLines(path))
            {
                var pair = line.Split('=', 2, StringSplitOptions.TrimEntries);
                if (pair.Length != 2 || pair[1].Length == 0) continue;
                if (pair[0] == "SEED_ADDR") seed = pair[1];
                if (pair[0] == "SEED_ID") id = pair[1];
            }
        }
        return (seed, id);
    }
}
