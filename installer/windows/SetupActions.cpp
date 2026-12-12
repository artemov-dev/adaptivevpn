#include <windows.h>
#include <commctrl.h>
#include <msi.h>
#include <sddl.h>
#include <shlobj.h>
#include <strsafe.h>
#include <new>

#ifdef __MINGW32__
// MinGW omits these legacy SAL aliases used by the WiX SDK headers.
#define __in _In_
#define __out _Out_
#define __in_z _In_z_
#define __in_z_opt _In_opt_z_
#define __in_ecount_z_opt(size) _In_reads_opt_z_(size)
#define __out_ecount_opt(size) _Out_writes_opt_(size)
#endif

#include <BootstrapperApplication.h>
#include <BAFunctions.h>

namespace {

constexpr wchar_t ownerKey[] = L"Software\\AdaptiveVPN\\Installer";
constexpr wchar_t clientSuffix[] = L"\\AdaptiveVPN Client\\AdaptiveVPN.exe";

struct SetupContext {
    IBootstrapperEngine* engine;
    HWND install;
    HWND repair;
    HWND uninstall;
};

HRESULT ReadCaller(wchar_t (&sid)[SECURITY_MAX_SID_SIZE * 3], bool& elevated) {
    HANDLE token = nullptr;
    if (!OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &token)) {
        return HRESULT_FROM_WIN32(GetLastError());
    }
    TOKEN_ELEVATION elevation{};
    alignas(TOKEN_USER) BYTE user[sizeof(TOKEN_USER) + SECURITY_MAX_SID_SIZE]{};
    DWORD length = 0;
    LPWSTR text = nullptr;
    HRESULT result = S_OK;
    if (!GetTokenInformation(token, TokenElevation, &elevation, sizeof(elevation), &length) ||
        !GetTokenInformation(token, TokenUser, user, sizeof(user), &length) ||
        !ConvertSidToStringSidW(reinterpret_cast<TOKEN_USER*>(user)->User.Sid, &text)) {
        result = HRESULT_FROM_WIN32(GetLastError());
    } else {
        elevated = elevation.TokenIsElevated != 0;
        result = StringCchCopyW(sid, ARRAYSIZE(sid), text);
    }
    LocalFree(text);
    CloseHandle(token);
    return result;
}

bool FindClientForCaller(wchar_t (&path)[MAX_PATH]) {
    wchar_t caller[SECURITY_MAX_SID_SIZE * 3]{};
    bool elevated = true;
    if (FAILED(ReadCaller(caller, elevated)) || elevated) {
        return false;
    }
    wchar_t owner[ARRAYSIZE(caller)]{};
    DWORD length = sizeof(owner);
    if (RegGetValueW(HKEY_LOCAL_MACHINE, ownerKey, L"OperatorSid", RRF_RT_REG_SZ | RRF_SUBKEY_WOW6464KEY,
                     nullptr, owner, &length) != ERROR_SUCCESS ||
        CompareStringOrdinal(caller, -1, owner, -1, FALSE) != CSTR_EQUAL) {
        return false;
    }

    PWSTR programFiles = nullptr;
    if (FAILED(SHGetKnownFolderPath(FOLDERID_ProgramFiles, KF_FLAG_DONT_VERIFY, nullptr, &programFiles))) {
        return false;
    }
    const HRESULT result = StringCchPrintfW(path, ARRAYSIZE(path), L"%ls%ls", programFiles, clientSuffix);
    CoTaskMemFree(programFiles);
    if (FAILED(result)) {
        return false;
    }
    const DWORD attributes = GetFileAttributesW(path);
    return attributes != INVALID_FILE_ATTRIBUTES && (attributes & FILE_ATTRIBUTE_DIRECTORY) == 0;
}

void RefreshOpenButton(IBootstrapperEngine* engine) {
    wchar_t path[MAX_PATH]{};
    engine->SetVariableNumeric(L"AdaptiveVPNCanOpen", FindClientForCaller(path));
}

bool HasMatchingMsiSource(IBootstrapperEngine* engine) {
    wchar_t productCode[39]{};
    wchar_t embeddedName[MAX_PATH]{};
    SIZE_T length = ARRAYSIZE(productCode);
    if (FAILED(engine->GetVariableString(L"AdaptiveVPNMsiProductCode", productCode, &length))) {
        return false;
    }
    length = ARRAYSIZE(embeddedName);
    if (FAILED(engine->GetVariableString(L"AdaptiveVPNMsiName", embeddedName, &length))) {
        return false;
    }

    // SecureRepair resolves the original package name within the source directory.
    wchar_t installedName[MAX_PATH]{};
    DWORD nameLength = ARRAYSIZE(installedName);
    const UINT status = MsiSourceListGetInfoW(productCode, nullptr, MSIINSTALLCONTEXT_MACHINE, MSICODE_PRODUCT,
                                              L"PackageName", installedName, &nameLength);
    return status == ERROR_SUCCESS && CompareStringOrdinal(embeddedName, -1, installedName, -1, TRUE) == CSTR_EQUAL;
}

bool OpenClient(HWND window) {
    wchar_t path[MAX_PATH]{};
    STARTUPINFOW startup{};
    startup.cb = sizeof(startup);
    PROCESS_INFORMATION process{};
    if (FindClientForCaller(path) &&
        CreateProcessW(path, nullptr, nullptr, nullptr, FALSE, 0, nullptr, nullptr, &startup, &process)) {
        CloseHandle(process.hThread);
        CloseHandle(process.hProcess);
        return true;
    } else {
        MessageBoxW(window, L"Не удалось открыть AdaptiveVPN. Запустите клиент из меню «Пуск» под учётной записью оператора.",
                    L"AdaptiveVPN", MB_OK | MB_ICONWARNING);
        return false;
    }
}

void RunSetupAction(SetupContext& setup, HWND button) {
    BOOL ready = FALSE;
    if (!button || FAILED(setup.engine->EvaluateCondition(L"AdaptiveVPNReady", &ready)) || !ready) {
        return;
    }
    if (FAILED(setup.engine->SetVariableNumeric(L"AdaptiveVPNReady", 0))) {
        return;
    }
    // Let WixStdBA run its normal planning and progress handlers for this action.
    SendMessageW(GetParent(button), WM_COMMAND, MAKEWPARAM(GetDlgCtrlID(button), BN_CLICKED),
                 reinterpret_cast<LPARAM>(button));
}

HRESULT WINAPI HandleEvent(BA_FUNCTIONS_MESSAGE message, const LPVOID args, LPVOID results, LPVOID context) {
    auto& setup = *static_cast<SetupContext*>(context);
    switch (message) {
    case BA_FUNCTIONS_MESSAGE_ONTHEMELOADED:
        break;
    case BA_FUNCTIONS_MESSAGE_ONTHEMECONTROLLOADED: {
        const auto& control = *static_cast<const BA_FUNCTIONS_ONTHEMECONTROLLOADED_ARGS*>(args);
        if (!control.wzName) {
            break;
        }
        if (lstrcmpW(control.wzName, L"InstallButton") == 0) { setup.install = control.hWnd; }
        else if (lstrcmpW(control.wzName, L"RepairButton") == 0) { setup.repair = control.hWnd; }
        else if (lstrcmpW(control.wzName, L"UninstallButton") == 0) { setup.uninstall = control.hWnd; }
        break;
    }
    case BA_FUNCTIONS_MESSAGE_ONTHEMECONTROLWMCOMMAND: {
        const auto& control = *static_cast<const BA_FUNCTIONS_ONTHEMECONTROLWMCOMMAND_ARGS*>(args);
        if (HIWORD(control.wParam) != BN_CLICKED || !control.wzName ||
            !IsWindowVisible(control.hWnd) || !IsWindowEnabled(control.hWnd)) {
            return E_NOTIMPL;
        }
        const HWND window = GetAncestor(control.hWnd, GA_ROOT);
        if (lstrcmpW(control.wzName, L"OpenInstalledButton") == 0) {
            OpenClient(window);
        } else if (lstrcmpW(control.wzName, L"OpenFinishedButton") == 0) {
            if (OpenClient(window)) {
                PostMessageW(window, WM_CLOSE, 0, 0);
            }
        } else if (lstrcmpW(control.wzName, L"InstallOrUpdateButton") == 0) {
            RunSetupAction(setup, setup.install);
        } else if (lstrcmpW(control.wzName, L"RestoreButton") == 0) {
            RunSetupAction(setup, setup.repair);
        } else if (lstrcmpW(control.wzName, L"RemoveButton") == 0) {
            if (MessageBoxW(window, L"Удалить приложение и службу AdaptiveVPN? Профили и настройки сохранятся.",
                            L"Удаление AdaptiveVPN", MB_YESNO | MB_DEFBUTTON2 | MB_ICONWARNING) == IDYES) {
                RunSetupAction(setup, setup.uninstall);
            }
        } else {
            return E_NOTIMPL;
        }
        static_cast<BA_FUNCTIONS_ONTHEMECONTROLWMCOMMAND_RESULTS*>(results)->fProcessed = TRUE;
        return S_OK;
    }
    case BA_FUNCTIONS_MESSAGE_ONDETECTPACKAGECOMPLETE: {
        const auto& package = *static_cast<const BA_ONDETECTPACKAGECOMPLETE_ARGS*>(args);
        if (SUCCEEDED(package.hrStatus) && lstrcmpW(package.wzPackageId, L"AdaptiveVPNMsi") == 0) {
            const bool installed = package.state == BOOTSTRAPPER_PACKAGE_STATE_PRESENT;
            setup.engine->SetVariableNumeric(L"AdaptiveVPNMsiPresent", installed);
            setup.engine->SetVariableNumeric(L"AdaptiveVPNCanRepair", installed && HasMatchingMsiSource(setup.engine));
            RefreshOpenButton(setup.engine);
            setup.engine->SetVariableNumeric(L"AdaptiveVPNReady", 1);
        }
        break;
    }
    case BA_FUNCTIONS_MESSAGE_ONPLANBEGIN:
        setup.engine->SetVariableNumeric(L"AdaptiveVPNReady", 0);
        break;
    case BA_FUNCTIONS_MESSAGE_ONPLANMSIPACKAGE: {
        const auto& package = *static_cast<const BA_ONPLANMSIPACKAGE_ARGS*>(args);
        if (package.fExecute && package.action == BOOTSTRAPPER_ACTION_STATE_REPAIR &&
            lstrcmpW(package.wzPackageId, L"AdaptiveVPNMsi") == 0) {
            static_cast<BA_ONPLANMSIPACKAGE_RESULTS*>(results)->fileVersioning = BOOTSTRAPPER_MSI_FILE_VERSIONING_ALL;
        }
        break;
    }
    case BA_FUNCTIONS_MESSAGE_ONEXECUTECOMPLETE:
        RefreshOpenButton(setup.engine);
        break;
    case BA_FUNCTIONS_MESSAGE_ONDESTROY:
        delete &setup;
        break;
    default:
        return E_NOTIMPL;
    }
    return S_OK;
}

} // namespace

extern "C" __declspec(dllexport) HRESULT WINAPI BAFunctionsCreate(const BA_FUNCTIONS_CREATE_ARGS* args,
                                                                  BA_FUNCTIONS_CREATE_RESULTS* results) {
    if (args->pCommand->action == BOOTSTRAPPER_ACTION_REPAIR) {
        const HRESULT result = args->pEngine->SetVariableNumeric(L"AdaptiveVPNRepairRequested", 1);
        if (FAILED(result)) {
            return result;
        }
    }
    HKEY service = nullptr;
    const LSTATUS status = RegOpenKeyExW(HKEY_LOCAL_MACHINE, L"SYSTEM\\CurrentControlSet\\Services\\AdaptiveVPN",
                                        0, KEY_QUERY_VALUE, &service);
    if (service) {
        RegCloseKey(service);
    }
    if (status == ERROR_FILE_NOT_FOUND || status == ERROR_PATH_NOT_FOUND) {
        // Supply the caller before Burn requests elevation, including credential elevation.
        wchar_t sid[SECURITY_MAX_SID_SIZE * 3]{};
        bool elevated = false;
        HRESULT result = ReadCaller(sid, elevated);
        if (FAILED(result)) {
            return result;
        }
        result = args->pEngine->SetVariableString(L"AdaptiveVPNFreshOperator", sid, FALSE);
        if (FAILED(result)) {
            return result;
        }
    }

    auto* context = new (std::nothrow) SetupContext{args->pEngine, nullptr, nullptr, nullptr};
    if (!context) {
        return E_OUTOFMEMORY;
    }
    results->pfnBAFunctionsProc = HandleEvent;
    results->pvBAFunctionsProcContext = context;
    return S_OK;
}
