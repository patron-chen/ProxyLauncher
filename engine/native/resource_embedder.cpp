#define WIN32_LEAN_AND_MEAN
#include <windows.h>

#include <fstream>
#include <iostream>
#include <string>
#include <vector>

namespace {

constexpr WORD kRtIcon = 3;
constexpr WORD kRtGroupIcon = 14;
constexpr WORD kRtRcData = 10;
constexpr WORD kGroupIconId = 1;
constexpr WORD kSpoofDllResourceId = 201;

std::vector<BYTE> ReadFile(const wchar_t* path) {
    std::ifstream file(path, std::ios::binary | std::ios::ate);
    if (!file) return {};
    const std::streamsize size = file.tellg();
    if (size <= 0) return {};
    std::vector<BYTE> data(static_cast<size_t>(size));
    file.seekg(0);
    if (!file.read(reinterpret_cast<char*>(data.data()), size)) return {};
    return data;
}

WORD Read16(const std::vector<BYTE>& data, size_t offset) {
    return static_cast<WORD>(data[offset] | (static_cast<WORD>(data[offset + 1]) << 8));
}

DWORD Read32(const std::vector<BYTE>& data, size_t offset) {
    return static_cast<DWORD>(data[offset] | (static_cast<DWORD>(data[offset + 1]) << 8) |
        (static_cast<DWORD>(data[offset + 2]) << 16) | (static_cast<DWORD>(data[offset + 3]) << 24));
}

void Write16(std::vector<BYTE>& data, size_t offset, WORD value) {
    data[offset] = static_cast<BYTE>(value & 0xFF);
    data[offset + 1] = static_cast<BYTE>(value >> 8);
}

bool Update(HANDLE handle, WORD type, WORD name, const BYTE* data, DWORD size) {
    return UpdateResourceW(handle, MAKEINTRESOURCEW(type), MAKEINTRESOURCEW(name), 0,
        const_cast<BYTE*>(data), size) != FALSE;
}

bool Embed(const wchar_t* exe_path, const wchar_t* icon_path, const wchar_t* dll_path) {
    const std::vector<BYTE> icon = ReadFile(icon_path);
    const std::vector<BYTE> dll = ReadFile(dll_path);
    if (icon.size() < 6 || dll.empty() || Read16(icon, 0) != 0 || Read16(icon, 2) != 1) {
        std::wcerr << L"invalid icon or DLL input\n";
        return false;
    }
    const WORD count = Read16(icon, 4);
    if (!count || icon.size() < 6 + static_cast<size_t>(count) * 16) {
        std::wcerr << L"invalid icon directory\n";
        return false;
    }

    HANDLE update = BeginUpdateResourceW(exe_path, FALSE);
    if (!update) {
        std::wcerr << L"BeginUpdateResourceW failed: " << GetLastError() << L"\n";
        return false;
    }
    bool discard = true;
    std::vector<BYTE> group(6 + static_cast<size_t>(count) * 14);
    CopyMemory(group.data(), icon.data(), 6);
    for (WORD index = 0; index < count; ++index) {
        const size_t source = 6 + static_cast<size_t>(index) * 16;
        const size_t destination = 6 + static_cast<size_t>(index) * 14;
        const DWORD bytes = Read32(icon, source + 8);
        const DWORD offset = Read32(icon, source + 12);
        if (offset > icon.size() || bytes > icon.size() - offset ||
            !Update(update, kRtIcon, static_cast<WORD>(index + 1), icon.data() + offset, bytes)) {
            std::wcerr << L"UpdateResourceW icon failed: " << GetLastError() << L"\n";
            EndUpdateResourceW(update, TRUE);
            return false;
        }
        CopyMemory(group.data() + destination, icon.data() + source, 12);
        Write16(group, destination + 12, static_cast<WORD>(index + 1));
    }
    if (!Update(update, kRtGroupIcon, kGroupIconId, group.data(), static_cast<DWORD>(group.size())) ||
        !Update(update, kRtRcData, kSpoofDllResourceId, dll.data(), static_cast<DWORD>(dll.size()))) {
        std::wcerr << L"UpdateResourceW group/DLL failed: " << GetLastError() << L"\n";
    } else {
        discard = false;
    }
    if (!EndUpdateResourceW(update, discard)) {
        std::wcerr << L"EndUpdateResourceW failed: " << GetLastError() << L"\n";
        return false;
    }
    return !discard;
}

}  // namespace

int wmain(int argc, wchar_t** argv) {
    if (argc != 4) {
        std::wcerr << L"usage: resource-embedder <exe> <icon> <dll>\n";
        return 2;
    }
    return Embed(argv[1], argv[2], argv[3]) ? 0 : 1;
}
