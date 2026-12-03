// L2 Service: SSE frame parsing (contract messages.md; isomorphic to cocos sseParser.ts).
// Feed line by line (the engine-side network callback splits on lines); an empty line settles one frame; comment frames (:) and unknown fields are tolerated;
// multi-line data is joined with "\n" per the SSE spec. The push is a hint, and the pull endpoints are authoritative for business facts.
#ifndef COURIER_SERVICE_SSE_PARSER_HPP
#define COURIER_SERVICE_SSE_PARSER_HPP

#include <optional>
#include <string>

namespace courier {

struct SseEvent {
    std::string type;  // the event field (default = "")
    std::string data;  // the data field (multi-line joined with "\n")
    std::string id;    // the id field (default = "")
};

class SseParser {
public:
    /// Feed one line (without the newline); returns the settled frame (when the line is empty and the frame has content).
    std::optional<SseEvent> feed_line(const std::string& line) {
        if (line.empty()) {
            if (!in_frame_) {
                return std::nullopt;  // an empty line after pure comments: no frame settles
            }
            SseEvent event{event_type_, data_, id_};
            reset();
            return event;
        }
        if (line[0] == ':') {
            return std::nullopt;  // heartbeat/comment: ignored, no frame started
        }
        std::string field;
        std::string value;
        const std::size_t colon = line.find(':');
        if (colon == std::string::npos) {
            field = line;
        } else {
            field = line.substr(0, colon);
            value = line.substr(colon + 1);
            if (!value.empty() && value[0] == ' ') {
                value.erase(0, 1);  // strip only the single space after the colon (SSE spec)
            }
        }
        if (field == "event") {
            event_type_ = value;
            in_frame_ = true;
        } else if (field == "data") {
            data_ = in_frame_ && !data_.empty() ? data_ + "\n" + value : value;
            in_frame_ = true;
        } else if (field == "id") {
            id_ = value;
            in_frame_ = true;
        }
        // Unknown fields (retry etc.) are tolerated and ignored (contract versioning.md).
        return std::nullopt;
    }

    /// Clear half-frame residue before reconnecting.
    void reset() {
        in_frame_ = false;
        event_type_.clear();
        data_.clear();
        id_.clear();
    }

private:
    bool in_frame_ = false;
    std::string event_type_;
    std::string data_;
    std::string id_;
};

}  // namespace courier

#endif  // COURIER_SERVICE_SSE_PARSER_HPP
