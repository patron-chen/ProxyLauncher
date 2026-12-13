using System.IO;
using System.Text;
using System.Text.Json;

namespace ProxyLauncherGui;

// 借鉴 ProxyLane ProfileShareCodec：带 required_features 能力声明与严格字段白名单校验的配置分享码
internal static class ProfileShareCodec
{
    public const string Prefix = "plaunch://profile/v1/";

    private static readonly HashSet<string> SupportedFeatures = new(StringComparer.Ordinal)
    {
        "proxy.basic.v1",
        "proxy.transparent.v1",
        "dns.fakeip.v1"
    };

    private static readonly HashSet<string> AllowedRootFields = new(StringComparer.Ordinal)
    {
        "version",
        "required_features",
        "preset",
        "metadata"
    };

    private static readonly HashSet<string> AllowedPresetFields = new(StringComparer.Ordinal)
    {
        "name",
        "address",
        "remoteDnsFakeIp",
        "blockUdp",
        "blockIpv6",
        "fakeIpCidr"
    };

    public static string EncodePreset(ProxyPreset preset)
    {
        var features = new List<string> { "proxy.basic.v1", "proxy.transparent.v1" };
        if (!string.IsNullOrWhiteSpace(preset.FakeIpCidr))
        {
            features.Add("dns.fakeip.v1");
        }

        var payload = new Dictionary<string, object?>
        {
            ["version"] = 1,
            ["required_features"] = features,
            ["preset"] = new Dictionary<string, object?>
            {
                ["name"] = preset.Name,
                ["address"] = preset.Address,
                ["remoteDnsFakeIp"] = preset.RemoteDnsFakeIp,
                ["blockUdp"] = preset.BlockUdp,
                ["blockIpv6"] = preset.BlockIpv6,
                ["fakeIpCidr"] = preset.FakeIpCidr
            }
        };

        var json = JsonSerializer.Serialize(payload);
        var encoded = Base64UrlEncode(Encoding.UTF8.GetBytes(json));
        return Prefix + encoded;
    }

    public static ProxyPreset DecodePreset(string shareCode)
    {
        var trimmed = shareCode?.Trim() ?? string.Empty;
        if (!trimmed.StartsWith("plaunch://profile/", StringComparison.OrdinalIgnoreCase))
        {
            throw new InvalidDataException("无效的配置分享码前缀，应以 plaunch://profile/v1/ 开头。");
        }
        if (!trimmed.StartsWith(Prefix, StringComparison.Ordinal))
        {
            throw new InvalidDataException("不受支持的分享码格式版本，请升级应用启动器。");
        }

        byte[] raw;
        try
        {
            raw = Base64UrlDecode(trimmed[Prefix.Length..]);
        }
        catch (Exception ex)
        {
            throw new InvalidDataException("分享码 Base64URL 解码失败：" + ex.Message, ex);
        }

        using var doc = JsonDocument.Parse(raw);
        var root = doc.RootElement;
        if (root.ValueKind != JsonValueKind.Object)
        {
            throw new InvalidDataException("分享码载荷必须是 JSON 对象。");
        }

        foreach (var prop in root.EnumerateObject())
        {
            if (!AllowedRootFields.Contains(prop.Name))
            {
                throw new InvalidDataException($"分享码包含未知字段「{prop.Name}」，为防静默丢失配置已拒绝导入。");
            }
        }

        if (!root.TryGetProperty("version", out var versionProp) || versionProp.ValueKind != JsonValueKind.Number || versionProp.GetInt32() != 1)
        {
            throw new InvalidDataException("分享码版本号无效或不受支持。");
        }

        if (!root.TryGetProperty("required_features", out var featProp) || featProp.ValueKind != JsonValueKind.Array)
        {
            throw new InvalidDataException("分享码缺少 required_features 能力声明。");
        }

        var unsupported = new List<string>();
        foreach (var item in featProp.EnumerateArray())
        {
            if (item.ValueKind != JsonValueKind.String)
            {
                throw new InvalidDataException("required_features 中存在非法项。");
            }
            var feat = item.GetString()!;
            if (!SupportedFeatures.Contains(feat))
            {
                unsupported.Add(feat);
            }
        }
        if (unsupported.Count > 0)
        {
            throw new InvalidDataException($"当前版本不支持以下能力：{string.Join(", ", unsupported)}，请更新程序后再导入。");
        }

        if (!root.TryGetProperty("preset", out var presetProp) || presetProp.ValueKind != JsonValueKind.Object)
        {
            throw new InvalidDataException("分享码缺少 preset 配置对象。");
        }

        foreach (var prop in presetProp.EnumerateObject())
        {
            if (!AllowedPresetFields.Contains(prop.Name))
            {
                throw new InvalidDataException($"预设包含未知字段「{prop.Name}」，已拒绝导入。");
            }
        }

        var name = ReadRequiredString(presetProp, "name");
        var address = ReadStringOrEmpty(presetProp, "address");
        var remoteDns = ReadBool(presetProp, "remoteDnsFakeIp", true);
        var blockUdp = ReadBool(presetProp, "blockUdp", true);
        var blockIpv6 = ReadBool(presetProp, "blockIpv6", true);
        var fakeIpCidr = ReadOptionalString(presetProp, "fakeIpCidr");

        return new ProxyPreset(Guid.NewGuid(), name, address, remoteDns, blockUdp, blockIpv6, fakeIpCidr);
    }

    private static string ReadRequiredString(JsonElement obj, string key)
    {
        if (!obj.TryGetProperty(key, out var val) || val.ValueKind != JsonValueKind.String || string.IsNullOrWhiteSpace(val.GetString()))
        {
            throw new InvalidDataException($"分享码字段「{key}」缺失或为空。");
        }
        return val.GetString()!.Trim();
    }

    private static string ReadStringOrEmpty(JsonElement obj, string key)
    {
        if (!obj.TryGetProperty(key, out var val) || val.ValueKind == JsonValueKind.Null)
        {
            return string.Empty;
        }
        if (val.ValueKind != JsonValueKind.String)
        {
            throw new InvalidDataException($"分享码字段「{key}」类型错误。");
        }
        return val.GetString()!.Trim();
    }

    private static string? ReadOptionalString(JsonElement obj, string key)
    {
        if (!obj.TryGetProperty(key, out var val) || val.ValueKind == JsonValueKind.Null)
        {
            return null;
        }
        if (val.ValueKind != JsonValueKind.String)
        {
            throw new InvalidDataException($"分享码字段「{key}」类型错误。");
        }
        var text = val.GetString()?.Trim();
        return string.IsNullOrEmpty(text) ? null : text;
    }

    private static bool ReadBool(JsonElement obj, string key, bool fallback)
    {
        if (!obj.TryGetProperty(key, out var val))
        {
            return fallback;
        }
        if (val.ValueKind is not (JsonValueKind.True or JsonValueKind.False))
        {
            throw new InvalidDataException($"分享码字段「{key}」必须是布尔值。");
        }
        return val.GetBoolean();
    }

    private static string Base64UrlEncode(byte[] data)
    {
        return Convert.ToBase64String(data).TrimEnd('=').Replace('+', '-').Replace('/', '_');
    }

    private static byte[] Base64UrlDecode(string text)
    {
        var padded = text.Replace('-', '+').Replace('_', '/');
        var mod = padded.Length % 4;
        if (mod == 2) padded += "==";
        else if (mod == 3) padded += "=";
        else if (mod == 1) throw new FormatException("非法的 Base64URL 长度");
        return Convert.FromBase64String(padded);
    }
}
