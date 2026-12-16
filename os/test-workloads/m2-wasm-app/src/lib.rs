use wasi::http::outgoing_handler::{self, RequestOptions};
use wasi::http::types::{
    Fields, IncomingRequest, Method, OutgoingBody, OutgoingRequest, OutgoingResponse,
    ResponseOutparam, Scheme,
};

wasi::http::proxy::export!(Component);

struct Component;

impl wasi::exports::http::incoming_handler::Guest for Component {
    fn handle(request: IncomingRequest, response_out: ResponseOutparam) {
        let path_with_query = request.path_with_query().unwrap_or_default();
        let (path, query) = match path_with_query.split_once('?') {
            Some((p, q)) => (p, q),
            None => (path_with_query.as_str(), ""),
        };

        let body_json = match path {
            "/whoami" => handle_whoami(),
            "/probe" => handle_probe(query),
            _ => r#"{"error":"not found"}"#.to_string(),
        };

        let headers = Fields::new();
        let _ = headers.set(
            &"content-type".to_string(),
            &[b"application/json".to_vec()],
        );
        let response = OutgoingResponse::new(headers);
        let _ = response.set_status_code(200);
        let body = response.body().unwrap();
        let stream = body.write().unwrap();
        ResponseOutparam::set(response_out, Ok(response));

        let _ = stream.blocking_write_and_flush(body_json.as_bytes());
        drop(stream);
        let _ = OutgoingBody::finish(body, None);
    }
}

fn handle_whoami() -> String {
    // Verify host files are inaccessible from inside the Wasm sandbox.
    let host_escape_blocked = std::fs::read("/run/protos-init.sock").is_err()
        && std::fs::read("/os/manifest.json").is_err();
    let mut data_persisted = false;
    if std::fs::write("/data/wasm-marker.txt", b"persisted:app-wasm\n").is_ok() {
        if let Ok(raw) = std::fs::read_to_string("/data/wasm-marker.txt") {
            if raw.contains("persisted:app-wasm") {
                data_persisted = true;
            }
        }
    }
    let app_id = std::env::var("APPID").unwrap_or_else(|_| "app-wasm".to_string());
    let ipv6 = std::env::var("PROTOS_APP_IPV6").unwrap_or_default();
    format!(
        r#"{{"app_id":"{}","ipv6":"{}","runtime":"wasmtime-wasi-0.2","data_persisted":{},"host_escape_blocked":{}}}"#,
        json_escape(&app_id),
        json_escape(&ipv6),
        data_persisted,
        host_escape_blocked
    )
}

fn handle_probe(query: &str) -> String {
    let mut target_url = String::new();
    for pair in query.split('&') {
        if let Some((k, v)) = pair.split_once('=') {
            if k == "url" {
                target_url = url_decode(v);
            }
        }
    }
    if target_url.is_empty() {
        return r#"{"ok":false,"error":"missing url"}"#.to_string();
    }

    let rest = match target_url.strip_prefix("http://") {
        Some(r) => r,
        None => {
            return format!(
                r#"{{"ok":false,"error":"only http:// supported: {}"}}"#,
                json_escape(&target_url)
            );
        }
    };
    let (authority, path_q) = match rest.find('/') {
        Some(idx) => (&rest[..idx], &rest[idx..]),
        None => (rest, "/"),
    };

    let req = OutgoingRequest::new(Fields::new());
    let _ = req.set_method(&Method::Get);
    let _ = req.set_scheme(Some(&Scheme::Http));
    let _ = req.set_authority(Some(authority));
    let _ = req.set_path_with_query(Some(path_q));

    let opts = RequestOptions::new();
    let _ = opts.set_connect_timeout(Some(2_000_000_000)); // 2s
    let _ = opts.set_first_byte_timeout(Some(2_000_000_000));
    let _ = opts.set_between_bytes_timeout(Some(2_000_000_000));

    let future_resp = match outgoing_handler::handle(req, Some(opts)) {
        Ok(f) => f,
        Err(e) => {
            return format!(
                r#"{{"ok":false,"error":"outgoing handle: {:?}"}}"#,
                json_escape(&format!("{:?}", e))
            );
        }
    };

    let pollable = future_resp.subscribe();
    pollable.block();

    let incoming = match future_resp.get() {
        Some(Ok(Ok(resp))) => resp,
        Some(Ok(Err(e))) => {
            return format!(
                r#"{{"ok":false,"error":"{}"}}"#,
                json_escape(&format!("{:?}", e))
            );
        }
        other => {
            return format!(
                r#"{{"ok":false,"error":"unexpected response: {}"}}"#,
                json_escape(&format!("{:?}", other))
            );
        }
    };

    let status = incoming.status();
    let mut body_bytes = Vec::new();
    if let Ok(body) = incoming.consume() {
        if let Ok(stream) = body.stream() {
            loop {
                match stream.blocking_read(4096) {
                    Ok(chunk) if !chunk.is_empty() => {
                        body_bytes.extend_from_slice(&chunk);
                        if body_bytes.len() >= 4096 {
                            break;
                        }
                    }
                    _ => break,
                }
            }
        }
    }
    let body_str = String::from_utf8_lossy(&body_bytes).trim().to_string();
    let ok = (200..300).contains(&status);
    format!(
        r#"{{"ok":{},"status":{},"body":"{}"}}"#,
        ok,
        status,
        json_escape(&body_str)
    )
}

fn url_decode(input: &str) -> String {
    let bytes = input.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%' && i + 2 < bytes.len() {
            if let Ok(hex_str) = std::str::from_utf8(&bytes[i + 1..i + 3]) {
                if let Ok(val) = u8::from_str_radix(hex_str, 16) {
                    out.push(val);
                    i += 3;
                    continue;
                }
            }
        } else if bytes[i] == b'+' {
            out.push(b' ');
            i += 1;
            continue;
        }
        out.push(bytes[i]);
        i += 1;
    }
    String::from_utf8_lossy(&out).into_owned()
}

fn json_escape(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for ch in s.chars() {
        match ch {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => {}
            c => out.push(c),
        }
    }
    out
}
