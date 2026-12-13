#pragma once

#include <windows.h>

#include <cwchar>

#include "hook_common.h"

#ifndef PROC_THREAD_ATTRIBUTE_MITIGATION_POLICY
#define PROC_THREAD_ATTRIBUTE_MITIGATION_POLICY 0x00020007
#endif

#ifndef PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_MASK
#define PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_MASK (0x00000003ULL << 44)
#endif

#ifndef PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_ALWAYS_ON
#define PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_ALWAYS_ON (0x00000001ULL << 44)
#endif

#ifndef PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_ALLOW_STORE
#define PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_ALLOW_STORE (0x00000003ULL << 44)
#endif

namespace DeferredMitigation
{

// ProcessSignaturePolicy = 8 (PROCESS_MITIGATION_POLICY)
constexpr int kProcessSignaturePolicy = 8;

#pragma warning(push)
#pragma warning(disable : 4201)
struct BinarySignaturePolicy
{
    union
    {
        DWORD Flags;
        struct
        {
            DWORD MicrosoftSignedOnly : 1;
            DWORD StoreSignedOnly : 1;
            DWORD MitigationOptIn : 1;
            DWORD AuditMicrosoftSignedOnly : 1;
            DWORD AuditStoreSignedOnly : 1;
            DWORD ReservedFlags : 27;
        };
    };
};
#pragma warning(pop)

struct StartupInfoExView
{
    STARTUPINFOW StartupInfo;
    PPROC_THREAD_ATTRIBUTE_LIST lpAttributeList;
};

struct AttributeEntryView
{
    DWORD_PTR attribute;
    SIZE_T size;
    PVOID value;
};

using SetProcessMitigationPolicyFn = BOOL(WINAPI*)(int, PVOID, SIZE_T);

inline bool ReadDeferredCigFlags(DWORD* out_flags)
{
    if (out_flags)
    {
        *out_flags = 0;
    }
    wchar_t buffer[32]{};
    if (!HookCore::ReadEnvironment(HookCore::kDeferredCigEnvKey, buffer, ARRAYSIZE(buffer)))
    {
        return false;
    }
    const DWORD flags = static_cast<DWORD>(wcstoul(buffer, nullptr, 10));
    if (flags == 0)
    {
        return false;
    }
    if (out_flags)
    {
        *out_flags = flags;
    }
    return true;
}

// 在 SEH 保护下安全查找 PROC_THREAD_ATTRIBUTE_LIST 中的缓解策略指针
inline DWORD64* FindMitigationPolicyEntry(PPROC_THREAD_ATTRIBUTE_LIST attribute_list, SIZE_T* out_size = nullptr)
{
    if (out_size)
    {
        *out_size = 0;
    }
    if (!attribute_list)
    {
        return nullptr;
    }

    __try
    {
        const BYTE* raw = reinterpret_cast<const BYTE*>(attribute_list);
        const DWORD mask = *reinterpret_cast<const DWORD*>(raw);
        // Bit 7 对应 PROC_THREAD_ATTRIBUTE_MITIGATION_POLICY (1 << 7 == 0x80)
        if ((mask & 0x80u) == 0)
        {
            return nullptr;
        }

        const DWORD count = *reinterpret_cast<const DWORD*>(raw + 4);
        if (count == 0 || count > 64)
        {
            return nullptr;
        }

#ifdef _WIN64
        constexpr size_t kHeaderSize = 24;
#else
        constexpr size_t kHeaderSize = 20;
#endif
        for (DWORD index = 0; index < count; ++index)
        {
            AttributeEntryView entry{};
            memcpy(&entry, raw + kHeaderSize + static_cast<size_t>(index) * sizeof(AttributeEntryView), sizeof(entry));
            if (entry.attribute == PROC_THREAD_ATTRIBUTE_MITIGATION_POLICY &&
                entry.size >= sizeof(DWORD64) &&
                entry.value != nullptr)
            {
                if (out_size)
                {
                    *out_size = entry.size;
                }
                return reinterpret_cast<DWORD64*>(entry.value);
            }
        }
    }
    __except (EXCEPTION_EXECUTE_HANDLER)
    {
        return nullptr;
    }

    return nullptr;
}

inline DWORD64* FindMitigationPolicyInStartupInfo(LPSTARTUPINFOW startup_info, SIZE_T* out_size = nullptr)
{
    if (out_size)
    {
        *out_size = 0;
    }
    if (!startup_info || startup_info->cb < sizeof(StartupInfoExView))
    {
        return nullptr;
    }
    const auto* startup_ex = reinterpret_cast<const StartupInfoExView*>(startup_info);
    if (!startup_ex->lpAttributeList)
    {
        return nullptr;
    }
    return FindMitigationPolicyEntry(startup_ex->lpAttributeList, out_size);
}

// 创建子进程期间临时剥离 CIG (BLOCK_NON_MICROSOFT_BINARIES) 并在析构时还原调用方内存
class ScopedMitigationDeferral
{
public:
    ScopedMitigationDeferral(DWORD64* policy_ptr, SIZE_T policy_size)
        : policy_ptr_(policy_ptr)
        , policy_size_(policy_size)
    {
        if (!policy_ptr_ || policy_size_ < sizeof(DWORD64))
        {
            return;
        }
        TryDefer();
    }

    ~ScopedMitigationDeferral()
    {
        Restore();
    }

    ScopedMitigationDeferral(const ScopedMitigationDeferral&) = delete;
    ScopedMitigationDeferral& operator=(const ScopedMitigationDeferral&) = delete;

    bool IsDeferred() const
    {
        return deferred_;
    }

    DWORD DeferredSignatureFlags() const
    {
        return deferred_signature_flags_;
    }

    void Restore()
    {
        if (!deferred_ || !policy_ptr_)
        {
            return;
        }
        TryRestore();
        deferred_ = false;
    }

private:
    void TryDefer()
    {
        __try
        {
            original_policy_ = *policy_ptr_;
            const DWORD64 cig_bits = original_policy_ & PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_MASK;
            if (cig_bits == 0)
            {
                return;
            }
            BinarySignaturePolicy sig{};
            sig.Flags = 0;
            if (cig_bits == PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_ALWAYS_ON)
            {
                sig.MicrosoftSignedOnly = 1;
            }
            else if (cig_bits == PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_ALLOW_STORE)
            {
                sig.MicrosoftSignedOnly = 1;
                sig.StoreSignedOnly = 1;
            }
            else
            {
                sig.MicrosoftSignedOnly = 1;
            }

            *policy_ptr_ = original_policy_ & ~PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_MASK;
            deferred_signature_flags_ = sig.Flags;
            deferred_ = true;
        }
        __except (EXCEPTION_EXECUTE_HANDLER)
        {
            deferred_ = false;
            deferred_signature_flags_ = 0;
        }
    }

    void TryRestore()
    {
        __try
        {
            *policy_ptr_ = original_policy_;
        }
        __except (EXCEPTION_EXECUTE_HANDLER)
        {
        }
    }

    DWORD64* policy_ptr_ = nullptr;
    SIZE_T policy_size_ = 0;
    bool deferred_ = false;
    DWORD64 original_policy_ = 0;
    DWORD deferred_signature_flags_ = 0;
};

// 子进程加载完 Hook 后消费环境变量并恢复原始 CIG 策略，避免泄漏给孙进程
inline bool RestoreCigPolicy()
{
    DWORD flags = 0;
    if (!ReadDeferredCigFlags(&flags))
    {
        return false;
    }

    // 立即清除环境变量，确保不向孙进程传播
    SetEnvironmentVariableW(HookCore::kDeferredCigEnvKey, nullptr);

    HMODULE kernel32 = GetModuleHandleW(L"kernel32.dll");
    if (!kernel32)
    {
        return false;
    }
    auto set_policy = reinterpret_cast<SetProcessMitigationPolicyFn>(
        GetProcAddress(kernel32, "SetProcessMitigationPolicy"));
    if (!set_policy)
    {
        return false;
    }

    BinarySignaturePolicy policy{};
    policy.Flags = flags;
    const BOOL restored = set_policy(kProcessSignaturePolicy, &policy, sizeof(policy));
    if (!restored)
    {
        HookCore::LogDiagnostic(L"RestoreCigPolicy", GetLastError(), L"SetProcessMitigationPolicy failed");
        return false;
    }
    HookCore::LogInfo(L"deferred CIG policy restored");
    return true;
}

}  // namespace DeferredMitigation
