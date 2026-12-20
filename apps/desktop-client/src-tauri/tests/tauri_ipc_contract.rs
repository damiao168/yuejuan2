//! 从实际注册及命令定义生成 WebView 调用签名。二进制 IPC 在普通 JSON 参数外另行校验。

use std::collections::{BTreeMap, BTreeSet};
use std::fmt::Write;
use std::fs;
use std::path::Path;
use syn::parse::Parser;
use syn::punctuated::Punctuated;
use syn::visit::{self, Visit};
use syn::{
    Expr, FnArg, GenericArgument, Item, Lit, Macro, Meta, Pat, PathArguments, ReturnType, Token,
    Type,
};

const TYPES: &str = r#"// 由 Rust 命令签名生成。更新方式见桌面客户端 README。
import type { CapabilityProbe, LocalLogEntry, OfflineDraftRecord, RuntimeDiagnostics, SyncQueueItem } from "../types";
import type { ArchivedCleanupCandidate, DurableDraftEnvelope, DurableSpoolFile, DurableStorageUsage, OfflineAccess, SpoolAssetInput, SpoolAssetSession } from "./durableStore";
import type { DesktopAccountScope, RememberedDesktopAccount, StoredDesktopCredentials } from "./localRuntime";
import type { SaveScannerProfileInput, ScannerDevice, ScannerIntegrationStatus, ScannerPreflightRequest, ScannerPreflightResult, ScannerProfile } from "./scannerProfile";

type SpoolMetadata = Omit<SpoolAssetInput, "file"> & { filename: string; mime: string; size: number; sha256: string };

export interface NativeCommands {
"#;

#[derive(Default)]
struct Registrations(Vec<String>);

impl<'source> Visit<'source> for Registrations {
    fn visit_macro(&mut self, mac: &'source Macro) {
        if mac
            .path
            .segments
            .last()
            .is_some_and(|part| part.ident == "generate_handler")
        {
            let paths = Punctuated::<syn::Path, Token![,]>::parse_terminated
                .parse2(mac.tokens.clone())
                .expect("parse Tauri command registry");
            self.0.extend(
                paths
                    .into_iter()
                    .map(|path| path.segments.last().unwrap().ident.to_string()),
            );
        }
        visit::visit_macro(self, mac);
    }
}

fn source_files(root: &Path, files: &mut Vec<syn::File>) {
    for entry in fs::read_dir(root).unwrap() {
        let path = entry.unwrap().path();
        if path.is_dir() {
            source_files(&path, files);
        } else if path.extension().is_some_and(|extension| extension == "rs") {
            let source = fs::read_to_string(&path).unwrap();
            files.push(
                syn::parse_file(&source).unwrap_or_else(|err| panic!("{}: {err}", path.display())),
            );
        }
    }
}

fn type_name(value: &Type) -> Option<String> {
    match value {
        Type::Path(path) => path.path.segments.last().map(|part| part.ident.to_string()),
        _ => None,
    }
}

fn ts_type(value: &Type, command: &str) -> String {
    if let Type::Tuple(tuple) = value {
        if tuple.elems.is_empty() {
            return "void".into();
        }
        return format!(
            "[{}]",
            tuple
                .elems
                .iter()
                .map(|value| ts_type(value, command))
                .collect::<Vec<_>>()
                .join(", ")
        );
    }
    let Type::Path(path) = value else {
        panic!("unsupported Rust type in {command}");
    };
    let part = path.path.segments.last().unwrap();
    let name = part.ident.to_string();
    let arguments: Vec<_> = match &part.arguments {
        PathArguments::None => Vec::new(),
        PathArguments::AngleBracketed(args) => args
            .args
            .iter()
            .map(|argument| match argument {
                GenericArgument::Type(value) => value,
                _ => panic!("unsupported generic argument in {command}"),
            })
            .collect(),
        _ => panic!("unsupported type arguments in {command}"),
    };
    match (name.as_str(), arguments.as_slice()) {
        ("Result", [value, error]) => {
            assert_eq!(
                type_name(error).as_deref(),
                Some("String"),
                "IPC error representation changed in {command}"
            );
            ts_type(value, command)
        }
        ("Vec", [value]) => format!("Array<{}>", ts_type(value, command)),
        ("Option", [value]) => format!("{} | null", ts_type(value, command)),
        ("String", []) => "string".into(),
        ("bool", []) => "boolean".into(),
        ("i64" | "usize", []) => "number".into(),
        ("Response", []) => "ArrayBuffer".into(),
        ("DurableQueueItem", []) => "SyncQueueItem".into(),
        ("CleanupCandidate", []) => "ArchivedCleanupCandidate".into(),
        ("CleanupResult", []) => "{ removed: number; failures: string[] }".into(),
        ("StorageUsage", []) => "DurableStorageUsage".into(),
        ("OfflineDraftEnvelope", []) => "DurableDraftEnvelope".into(),
        ("SpoolAssetInput", []) => "SpoolMetadata".into(),
        ("AccountReference", []) => "DesktopAccountScope | { id: string }".into(),
        ("Value", []) if matches!(command, "load_durable_draft" | "save_durable_draft") => {
            "OfflineDraftRecord".into()
        }
        (
            "CapabilityProbe"
            | "RuntimeDiagnostics"
            | "LocalLogEntry"
            | "OfflineAccess"
            | "DesktopAccountScope"
            | "RememberedDesktopAccount"
            | "StoredDesktopCredentials"
            | "SpoolAssetSession"
            | "DurableSpoolFile"
            | "SaveScannerProfileInput"
            | "ScannerDevice"
            | "ScannerIntegrationStatus"
            | "ScannerPreflightRequest"
            | "ScannerPreflightResult"
            | "ScannerProfile",
            [],
        ) => name,
        _ => panic!("unsupported IPC type {name} in {command}; declare its wire representation"),
    }
}

fn camel_case(value: &str) -> String {
    let mut parts = value.split('_');
    let mut camel = parts.next().unwrap().to_string();
    for part in parts {
        let mut chars = part.chars();
        camel.push(chars.next().unwrap().to_ascii_uppercase());
        camel.extend(chars);
    }
    camel
}

fn wire_args(signature: &syn::Signature, command: &str) -> (String, bool) {
    let mut fields = Vec::new();
    let mut raw = false;
    for arg in &signature.inputs {
        let FnArg::Typed(arg) = arg else {
            panic!("unexpected self in {command}");
        };
        let Pat::Ident(name) = &*arg.pat else {
            panic!("unexpected argument in {command}");
        };
        let rust_name = type_name(&arg.ty);
        match rust_name.as_deref() {
            Some("AppHandle") => continue,
            Some("Request") => {
                raw = true;
                continue;
            }
            _ => (),
        }
        let optional = if rust_name.as_deref() == Some("Option") {
            "?"
        } else {
            ""
        };
        fields.push(format!(
            "{}{optional}: {}",
            camel_case(&name.ident.to_string()),
            ts_type(&arg.ty, command)
        ));
    }
    if raw {
        assert!(
            fields.is_empty(),
            "raw command {command} cannot also use JSON args"
        );
        return ("ArrayBuffer".into(), true);
    }
    if fields.is_empty() {
        ("Record<string, never>".into(), false)
    } else {
        (format!("{{ {} }}", fields.join("; ")), false)
    }
}

#[test]
fn native_ipc_signatures_match_generated_typescript() {
    let root = Path::new(env!("CARGO_MANIFEST_DIR"));
    let mut files = Vec::new();
    source_files(&root.join("src"), &mut files);
    let mut registry = Registrations::default();
    let mut commands = BTreeMap::new();
    let mut raw_headers = BTreeSet::new();
    for file in &files {
        registry.visit_file(file);
        for item in &file.items {
            if let Item::Const(constant) = item {
                if constant.ident.to_string().starts_with("SPOOL_")
                    && constant.ident.to_string().ends_with("_HEADER")
                {
                    let Expr::Lit(expr) = &*constant.expr else {
                        panic!("spool header must be a string literal");
                    };
                    let Lit::Str(header) = &expr.lit else {
                        panic!("spool header must be a string literal");
                    };
                    raw_headers.insert(header.value());
                }
            }
            let Item::Fn(function) = item else {
                continue;
            };
            let Some(attribute) = function.attrs.iter().find(|attr| {
                attr.path()
                    .segments
                    .iter()
                    .map(|part| part.ident.to_string())
                    .eq(["tauri", "command"].map(String::from))
            }) else {
                continue;
            };
            if let Meta::List(options) = &attribute.meta {
                assert_eq!(
                    options.tokens.to_string(),
                    "async",
                    "command renames need an explicit wire mapping"
                );
            }
            let name = function.sig.ident.to_string();
            assert!(
                commands.insert(name, &function.sig).is_none(),
                "duplicate command declaration"
            );
        }
    }
    let registered: BTreeSet<_> = registry.0.iter().cloned().collect();
    assert_eq!(
        registry.0.len(),
        registered.len(),
        "duplicate command registration"
    );
    assert!(!registered.is_empty());
    assert_eq!(
        registered,
        commands.keys().cloned().collect(),
        "all declared commands must be registered"
    );
    let mut generated = TYPES.to_string();
    for (command, signature) in commands {
        let (args, raw) = wire_args(signature, &command);
        let result = match &signature.output {
            ReturnType::Default => "void".into(),
            ReturnType::Type(_, value) => ts_type(value, &command),
        };
        let extras = if raw {
            "; headers: SpoolChunkHeaders"
        } else {
            ""
        };
        writeln!(
            generated,
            "  {command}: {{ args: {args}; result: {result}{extras} }};"
        )
        .unwrap();
    }
    generated.push_str("}\n\nexport interface SpoolChunkHeaders {\n");
    for header in raw_headers {
        writeln!(generated, "  \"{header}\": string;").unwrap();
    }
    generated.push_str("}\n");
    let path = root.join("../src/lib/nativeCommands.generated.ts");
    if std::env::var_os("EDUGRADE_REGENERATE_TAURI_IPC").is_some() {
        fs::write(&path, &generated).unwrap();
    }
    let actual = fs::read_to_string(&path)
        .unwrap_or_default()
        .replace("\r\n", "\n");
    assert_eq!(
        generated, actual,
        "regenerate the desktop TypeScript IPC contract and update its callers"
    );
}
