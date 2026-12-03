// L3 file TokenStore unit tests (isomorphic to cocos native.test.ts): save/load round-trip,
// clear removal, missing returns nullopt, corrupt JSON clears, read/write failure degradation, decode round-trip with core.
// Run:
//   cd sdks/ue/core
//   g++ -std=c++17 -Wall -Wextra -I. -I../contract -o /tmp/courier_ue_token_store_test token_store_test.cpp && /tmp/courier_ue_token_store_test
#include <cstdio>
#include <map>
#include <string>

#include "file_token_store.hpp"

static int gFailed = 0;

#define CHECK(cond, msg)                                     \
    do {                                                     \
        if (!(cond)) {                                       \
            std::printf("FAIL: %s\n", msg);                  \
            gFailed++;                                       \
        }                                                    \
    } while (0)

using namespace courier;

// In-memory filesystem fake (injected; simulates corrupt/unreadable scenarios).
class MemoryFs : public FileSystem {
public:
    std::map<std::string, std::string> files;
    bool read_fail = false;
    bool write_fail = false;
    bool remove_fail = false;

    bool read_file(const std::string& path, std::string& out) override {
        if (read_fail) return false;
        auto it = files.find(path);
        if (it == files.end()) return false;
        out = it->second;
        return true;
    }
    bool write_file(const std::string& path, const std::string& contents) override {
        if (write_fail) return false;
        files[path] = contents;
        return true;
    }
    bool remove_file(const std::string& path) override {
        if (remove_fail) return false;
        files.erase(path);
        return true;
    }
};

static SessionDto make_session() {
    SessionDto s;
    AccountDto acc;
    acc.id = "acc_1";
    acc.type = "GUEST";
    acc.status = "ACTIVE";
    acc.created_at = "t";
    s.account = acc;
    s.access_token = "access-1";
    s.access_expires_at = "t";
    s.refresh_token = "refresh-1";
    s.refresh_expires_at = "t";
    s.device_id = "device-1";
    return s;
}

int main() {
    const std::string path = "Saved/courier/session.json";

    // ---- save/load round-trip; clear removes; missing returns nullopt ----
    {
        MemoryFs fs;
        FileTokenStore store(&fs, path);

        CHECK(!store.load().has_value(), "empty store → nullopt");
        const SessionDto session = make_session();
        store.save(session);
        CHECK(fs.files.count(path) == 1, "save writes the file");
        CHECK(fs.files[path].find("\"accessToken\":\"access-1\"") != std::string::npos,
              "serialized session carries accessToken");
        const std::optional<SessionDto> loaded = store.load();
        CHECK(loaded.has_value(), "load after save returns session");
        CHECK(loaded->access_token == "access-1", "round-trip access_token");
        CHECK(loaded->refresh_token == "refresh-1", "round-trip refresh_token");
        CHECK(loaded->device_id == "device-1", "round-trip device_id");
        CHECK(loaded->account.has_value() && loaded->account->id == "acc_1", "round-trip account");

        store.clear();
        CHECK(fs.files.count(path) == 0, "clear removes the file");
        CHECK(!store.load().has_value(), "load after clear → nullopt");
    }

    // ---- Corrupt JSON: clears and returns nullopt (no backfire) ----
    {
        MemoryFs fs;
        fs.files[path] = "{not-json";
        FileTokenStore store(&fs, path);
        CHECK(!store.load().has_value(), "corrupt JSON → nullopt");
        CHECK(fs.files.count(path) == 0, "corrupt JSON is cleared");
    }

    // ---- Valid JSON but not a session object (string/number/array/`{}`): treated as unauthenticated and cleared ----
    {
        const char* bad_shapes[] = {"\"access-1\"", "42", "[]", "{}"};
        for (const char* shape : bad_shapes) {
            MemoryFs fs;
            fs.files[path] = shape;
            FileTokenStore store(&fs, path);
            CHECK(!store.load().has_value(), "non-session shape → nullopt");
            CHECK(fs.files.count(path) == 0, "non-session shape is cleared");
        }
    }

    // ---- Session shape missing required fields / empty tokens (an object but not a complete session): treated as unauthenticated and cleared ----
    {
        // Missing refreshToken/accessExpiresAt/refreshExpiresAt/deviceId (only accessToken).
        MemoryFs fs;
        fs.files[path] = "{\"accessToken\":\"x\"}";
        FileTokenStore store(&fs, path);
        CHECK(!store.load().has_value(), "partial session (missing fields) → nullopt");
        CHECK(fs.files.count(path) == 0, "partial session is cleared");

        // Empty-string accessToken/refreshToken.
        MemoryFs fs2;
        fs2.files[path] = "{\"accessToken\":\"\",\"refreshToken\":\"r\",\"accessExpiresAt\":\"t\",\"refreshExpiresAt\":\"t\",\"deviceId\":\"d\"}";
        FileTokenStore store2(&fs2, path);
        CHECK(!store2.load().has_value(), "empty accessToken → nullopt");
        CHECK(fs2.files.count(path) == 0, "empty accessToken session is cleared");

        MemoryFs fs3;
        fs3.files[path] = "{\"accessToken\":\"a\",\"refreshToken\":\"\",\"accessExpiresAt\":\"t\",\"refreshExpiresAt\":\"t\",\"deviceId\":\"d\"}";
        FileTokenStore store3(&fs3, path);
        CHECK(!store3.load().has_value(), "empty refreshToken → nullopt");
        CHECK(fs3.files.count(path) == 0, "empty refreshToken session is cleared");

        // Non-string required field (deviceId is a number).
        MemoryFs fs4;
        fs4.files[path] = "{\"accessToken\":\"a\",\"refreshToken\":\"r\",\"accessExpiresAt\":\"t\",\"refreshExpiresAt\":\"t\",\"deviceId\":42}";
        FileTokenStore store4(&fs4, path);
        CHECK(!store4.load().has_value(), "non-string deviceId → nullopt");
        CHECK(fs4.files.count(path) == 0, "non-string deviceId session is cleared");
    }

    // ---- Read/write failures: safe degradation (no throw) + failures observable via the error callback ----
    {
        MemoryFs fs;
        fs.files[path] = make_session().access_token;  // content is not an object (type mismatch)
        fs.read_fail = true;
        FileTokenStore store(&fs, path);
        CHECK(!store.load().has_value(), "read failure → nullopt");

        MemoryFs fs2;
        fs2.write_fail = true;
        int write_errors = 0;
        FileTokenStore store2(&fs2, path, [&write_errors](const std::string&) { write_errors++; });
        store2.save(make_session());  // write failure: silent (no throw)
        CHECK(fs2.files.empty(), "write failure leaves no file");
        CHECK(write_errors == 1, "write failure reported via error callback");

        int clear_errors = 0;
        FileTokenStore store3(&fs2, path, [&clear_errors](const std::string&) { clear_errors++; });
        store3.clear();  // a clear failure: the erase in remove_file does not fail, so this covers the success branch
        CHECK(clear_errors == 0, "clear success reports no error");

        int clear_failure_errors = 0;
        FileTokenStore store3_fail(&fs2, path,
                                   [&clear_failure_errors](const std::string&) { clear_failure_errors++; });
        fs2.remove_fail = true;
        store3_fail.clear();  // clear failure: silent (no throw), observable via the error callback
        CHECK(clear_failure_errors == 1, "clear failure reported via error callback");
        fs2.remove_fail = false;

        MemoryFs fs4;
        fs4.files[path] = "{}";
        int load_clear_errors = 0;
        FileTokenStore store4(&fs4, path,
                              [&load_clear_errors](const std::string&) { load_clear_errors++; });
        CHECK(!store4.load().has_value(), "empty-object shape → nullopt");
        CHECK(load_clear_errors == 0, "non-session clear success reports no error");
    }

    // ---- Non-session/corrupt data where the cleanup removal fails: still degrades as unauthenticated (no throw) ----
    {
        MemoryFs fs;
        fs.files[path] = "{\"accessToken\":\"x\"}";  // missing required fields → non-session
        fs.remove_fail = true;                        // removal fails
        int errors = 0;
        FileTokenStore store(&fs, path, [&errors](const std::string&) { errors++; });
        CHECK(!store.load().has_value(), "non-session clear failure → nullopt(不抛)");
        CHECK(errors == 1, "non-session clear failure reported via error callback");

        MemoryFs fs2;
        fs2.files[path] = "{not-json";  // corrupt data
        fs2.remove_fail = true;          // removal fails
        int errors2 = 0;
        FileTokenStore store2(&fs2, path, [&errors2](const std::string&) { errors2++; });
        CHECK(!store2.load().has_value(), "corrupt-data clear failure → nullopt(不抛)");
        CHECK(errors2 == 1, "corrupt-data clear failure reported via error callback");
    }

    // ---- Empty file: treated as unauthenticated ----
    {
        MemoryFs fs;
        fs.files[path] = "";
        FileTokenStore store(&fs, path);
        CHECK(!store.load().has_value(), "empty file → nullopt");
    }

    if (gFailed > 0) {
        std::printf("ue token store tests: %d failed\n", gFailed);
        return 1;
    }
    std::printf("ue token store tests: all green\n");
    return 0;
}
