#!/usr/bin/env python3
"""Rewrites a plugin's catalog entry for a release (run by .github/workflows/release.yml).

    registry-entry.py --plugin discord --version v1.0.1 \
        --image ghcr.io/sokel-dev/sokel-plugin-discord:1.0.1@sha256:... \
        --export export.yml --catalog <checkout of sokel-dev/sokel-registry>

A first release creates its entry from the export, <plugin>/docs and <plugin>/locales. Display metadata and deployment settings come
from the export when present, otherwise from the local manifest.yml or sokel.yaml (Go exports may omit them).
The released image replaces the first container target; other targets, environment variables and placement
notes are retained.
Local icon files and their optional same-name .license sidecars are copied with the entry. For an existing
entry, a nonempty icon choice stays catalog-owned; source files at that same relative path refresh its assets.
An entry without an icon inherits the exported icon or its matching local manifest's icon and assets.
An existing entry (plugins/sokel/<plugin>/manifest.yml in the catalog) becomes: the contract as `sokel-gen export yaml`
emits it from the plugin's code (credential, operations, events...), the entry's own plugin section (org, label,
desc, doc, icon) with the new version, and its deployment section with the container target pointing at the
released image, pinned by digest. An entry that declares capabilities (`implements`) keeps its shape — which
operations sit under which capability, and which inputs each lists (a capability tier may leave out optional inputs
it does not support) — but the definitions of the inputs and outputs it lists are refreshed from the export, so a
field added inside an existing input (a new filter bound, say) reaches the catalog. Inputs omitted by an individual
tier are reported. Source fields absent from the entire catalog entry require a catalog update or a documented
exclusion in the plugin's catalog-omissions.json.

Prints one JSON line: {"previous": ..., "version": ..., "contract_refreshed": bool, "contract_changed": bool,
"unlisted_inputs": [...]}.
Exits 2 when the version does not go up (the catalog's version gate would refuse it anyway).
"""
import argparse
import json
from pathlib import Path
import shutil
import re
import sys

import yaml


def semver(v):
    """Return SemVer precedence, ignoring build metadata and sorting releases above prereleases."""
    core = r"(0|[1-9][0-9]*)"
    identifiers = r"[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*"
    m = re.fullmatch(rf"v?{core}\.{core}\.{core}(?:-({identifiers}))?(?:\+{identifiers})?", v.strip())
    if not m:
        sys.exit(f"not a version: {v!r} (want vMAJOR.MINOR.PATCH[-PRERELEASE][+BUILD])")
    prerelease = m.group(4)
    parts = []
    for identifier in prerelease.split(".") if prerelease is not None else []:
        if identifier.isdigit():
            if len(identifier) > 1 and identifier.startswith("0"):
                sys.exit(f"not a version: {v!r} (numeric prerelease identifiers cannot have leading zeroes)")
            parts.append((0, int(identifier)))
        else:
            parts.append((1, identifier))
    return (*(int(m.group(i)) for i in (1, 2, 3)), prerelease is None, tuple(parts))


def by_id(ops):
    return {o.get("id"): o for o in (ops or [])}


def contract_of(doc):
    """The comparable contract: every section but plugin/deployment/implements, operation lists keyed by id."""
    out = {}
    for k, v in doc.items():
        if k in ("plugin", "deployment", "implements"):
            continue
        out[k] = by_id(v) if k in ("operations", "events") and isinstance(v, list) else v
    return out


def refresh_listed(entry, export):
    """Refreshes, in place, the definitions of the inputs and outputs an implements-declaring entry lists — under
    implements and in a flat operations list alike — from the export's operation of the same id. Returns the inputs
    the export has that the entry does not list, as "op.input"."""
    ops = by_id(export.get("operations"))
    unlisted = []

    def fix(op):
        new = ops.get(op.get("id"))
        if not new:
            return
        for key in ("inputs", "outputs"):
            fresh = {f.get("name"): f for f in new.get(key) or []}
            listed = op.get(key) or []
            for i, f in enumerate(listed):
                if f.get("name") in fresh:
                    listed[i] = fresh[f["name"]]
            if key == "inputs":
                names = {f.get("name") for f in listed}
                unlisted.extend(f"{op['id']}.{n}" for n in fresh if n not in names)

    for cap in entry.get("implements") or []:
        for op in cap.get("operations") or []:
            fix(op)
    for op in entry.get("operations") or []:
        fix(op)
    return unlisted


def declared_contract_paths(manifest):
    """Collect field paths across all tiers so narrower capability declarations can coexist."""
    paths = set()

    def add_fields(prefix, fields):
        for field in fields or []:
            path = f"{prefix}.{field['name']}"
            paths.add(path)
            add_fields(path, field.get("fields"))

    for section, field_groups in (("operations", ("inputs", "outputs")), ("events", ("fields",))):
        for group in [manifest, *(manifest.get("implements") or [])]:
            for member in group.get(section) or []:
                prefix = f"{section}.{member['id']}"
                paths.add(prefix)
                for fields in field_groups:
                    add_fields(f"{prefix}.{fields}", member.get(fields))
    add_fields("credential.fields", (manifest.get("credential") or {}).get("fields"))
    add_fields("events_common", manifest.get("events_common"))
    if manifest.get("oauth"):
        paths.add("oauth")
    return paths


def require_reviewed_omissions(entry, export, source):
    missing = declared_contract_paths(export) - declared_contract_paths(entry)
    if not missing:
        return
    omission_file = source / "catalog-omissions.json"
    if omission_file.exists() or omission_file.is_symlink():
        if not omission_file.resolve().is_relative_to(source) or not omission_file.is_file():
            sys.exit("catalog-omissions.json must be a file inside the plugin directory")
        reviewed = load_string_map(omission_file, "catalog omission file")
        if any(not reason.strip() for reason in reviewed.values()):
            sys.exit("catalog-omissions.json must explain every exclusion")
        missing = {path for path in missing
                   if not any(path == reviewed_path or path.startswith(reviewed_path + ".")
                              for reviewed_path in reviewed)}
    if missing:
        fields = "\n".join(f"  - {path}" for path in sorted(missing))
        sys.exit("Source contract declarations missing from the curated catalog entry:\n"
                 f"{fields}\n"
                 "Update the catalog entry, or record each intentional exclusion with a reason in catalog-omissions.json.")


def dump(obj):
    return yaml.safe_dump(obj, sort_keys=False, allow_unicode=True, width=1000, default_flow_style=False)


def display_strings(value):
    """Collect display keys to retire translations whose declarations changed."""
    keys = set()
    if isinstance(value, dict):
        for name, item in value.items():
            if name in ("label", "desc", "help", "placeholder") and isinstance(item, str):
                keys.add(item)
            keys.update(display_strings(item))
    elif isinstance(value, list):
        for item in value:
            keys.update(display_strings(item))
    return keys


def load_string_map(path, label):
    """Read a flat string map, rejecting duplicate keys."""
    def unique_pairs(pairs):
        result = {}
        for key, value in pairs:
            if key in result:
                raise ValueError("duplicate source key")
            result[key] = value
        return result

    try:
        value = json.loads(path.read_text(encoding="utf-8"), object_pairs_hook=unique_pairs)
        if not isinstance(value, dict) or any(
                not isinstance(key, str) or not key.strip() or not isinstance(item, str)
                for key, item in value.items()):
            raise ValueError("expected a flat map of nonempty keys to strings")
    except (OSError, UnicodeError, ValueError) as error:
        sys.exit(f"invalid {label} {path.name}: {error}")
    return value


def local_locales(source, required=False):
    """Read and validate locale assets before changing catalog files."""
    locales = {}
    for candidate in sorted((source / "locales").glob("*.json")):
        resolved = candidate.resolve()
        if not resolved.is_relative_to(source) or not resolved.is_file():
            sys.exit(f"invalid locale {candidate.name}: must be a file inside the plugin directory")
        locales[candidate.name] = load_string_map(resolved, "locale")
    if required and not ({"en.json", "zh-CN.json"} & locales.keys()):
        sys.exit("a first release requires locales/en.json or locales/zh-CN.json")
    return locales


def local_metadata(source, plugin_name):
    """Read distribution metadata only, never contracts, from a matching local manifest."""
    for filename in ("manifest.yml", "sokel.yaml"):
        candidate = source / filename
        if not candidate.exists() and not candidate.is_symlink():
            continue
        manifest = candidate.resolve()
        if not manifest.is_relative_to(source) or not manifest.is_file():
            sys.exit("local manifest must be inside the plugin directory and be a file")
        document = yaml.safe_load(manifest.read_text(encoding="utf-8"))
        if not isinstance(document, dict) or not isinstance(document.get("plugin"), dict):
            sys.exit("local manifest requires a plugin declaration")
        name = document["plugin"].get("name")
        if name != plugin_name:
            sys.exit(f"local manifest is for {name!r}, not {plugin_name}")
        deployment = document.get("deployment")
        if deployment is not None and not isinstance(deployment, dict):
            sys.exit("local manifest deployment must be a mapping")
        metadata = {}
        for key in ("label", "desc", "icon", "doc"):
            if key in document["plugin"]:
                value = document["plugin"][key]
                if not isinstance(value, str):
                    sys.exit(f"local manifest plugin.{key} must be a string")
                metadata[key] = value
        return metadata, deployment
    return {}, None


def local_icon_assets(source, target, icon, required=False):
    """Plan local icon copies before catalog writes; SDK validation owns image formats and size limits."""
    if icon is None:
        return []
    if not isinstance(icon, str):
        sys.exit("local icon must be a relative file path or a brand mark")
    icon = icon.strip()
    if not icon or icon.startswith("brand:"):
        return []
    relative = Path(icon)
    if relative.is_absolute() or ".." in relative.parts or ":" in icon or "\\" in icon or "\x00" in icon:
        sys.exit("local icon must be a path inside the plugin directory, not a URL")

    assets = []
    for name, must_exist in ((icon, required), (icon + ".license", False)):
        candidate = source / name
        destination = target / name
        try:
            origin = candidate.resolve()
            resolved_target = destination.resolve()
        except (OSError, RuntimeError, ValueError):
            sys.exit(f"local icon asset {name!r} has an invalid path or symlink")
        if not origin.is_relative_to(source) or not resolved_target.is_relative_to(target):
            sys.exit(f"local icon asset {name!r} must stay inside its plugin directory")
        if not candidate.exists():
            if must_exist or candidate.is_symlink():
                sys.exit(f"local icon asset {name!r} must be an existing file inside the plugin directory")
            continue
        if not origin.is_file():
            sys.exit(f"local icon asset {name!r} must be a file inside the plugin directory")
        if resolved_target.exists() and not resolved_target.is_file():
            sys.exit(f"local icon asset {name!r} destination must be a file")
        assets.append((origin, resolved_target))
    return assets


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--plugin", required=True)
    ap.add_argument("--version", required=True)
    ap.add_argument("--image", required=True, help="image reference, pinned by digest")
    ap.add_argument("--export", required=True, help="output of sokel-gen export yaml")
    ap.add_argument("--catalog", required=True, help="checkout of the catalog repository")
    a = ap.parse_args()

    path = f"{a.catalog}/plugins/sokel/{a.plugin}/manifest.yml"
    export_text = Path(a.export).read_text(encoding="utf-8")
    export = yaml.safe_load(export_text)
    if export.get("plugin", {}).get("name") != a.plugin:
        sys.exit(f"export is for {export.get('plugin', {}).get('name')!r}, not {a.plugin}")
    first_release = not Path(path).exists()
    source_root = Path(a.plugin).resolve()
    source_locales = local_locales(source_root, required=first_release)
    if first_release:
        # The first release supplies the contract and local documentation; the built image supplies its digest.
        if not re.fullmatch(r"[a-z0-9][a-z0-9-]*", a.plugin):
            sys.exit("invalid plugin name")
        if not re.search(r"@sha256:[0-9a-f]{64}$", a.image):
            sys.exit("a first official release requires an image digest")
        plugin = dict(export["plugin"], org="sokel", version="v0.0.0")
        source = Path(a.plugin).resolve()
        metadata, local_deploy = local_metadata(source, a.plugin)
        for key, value in metadata.items():
            plugin.setdefault(key, value)
        doc = (source / plugin.get("doc", "docs/" + a.plugin + ".md")).resolve()
        if not doc.is_relative_to(source) or not doc.is_file():
            sys.exit("a first release requires a local usage document")
        plugin["doc"] = "README.md"
        deployment = export.get("deployment")
        if deployment is None:
            deployment = local_deploy
        entry = {"plugin": plugin, "deployment": deployment}
        entry_text = ""
    else:
        entry_text = Path(path).read_text(encoding="utf-8")
        entry = yaml.safe_load(entry_text)

    previous = str(entry["plugin"].get("version", "v0.0.0"))
    if semver(a.version) <= semver(previous):
        print(f"{a.plugin}: {a.version} does not go up from {previous}", file=sys.stderr)
        sys.exit(2)
    # deployment: the first container target gets the released image; everything else stays.
    deployment = entry.get("deployment") or {"targets": [{"kind": "container", "ref": a.image}]}
    for t in deployment.get("targets", []):
        if t.get("kind") == "container":
            t["ref"] = a.image
            break
    else:
        deployment.setdefault("targets", []).append({"kind": "container", "ref": a.image})

    plugin = dict(entry["plugin"])
    plugin["name"] = a.plugin
    plugin["version"] = a.version
    inherited_icon = False
    catalog_icon = plugin.get("icon")
    if not first_release and (catalog_icon is None or isinstance(catalog_icon, str) and not catalog_icon.strip()):
        metadata, _ = local_metadata(Path(a.plugin).resolve(), a.plugin)
        icon = export["plugin"].get("icon")
        if icon is None or isinstance(icon, str) and not icon.strip():
            icon = metadata.get("icon")
        if icon is not None:
            plugin["icon"] = icon
            inherited_icon = True
    old_strings = display_strings(entry)
    target_root = Path(path).parent.resolve()
    icon_assets = local_icon_assets(Path(a.plugin).resolve(), target_root, plugin.get("icon"),
                                   required=first_release or inherited_icon)
    target_doc = (target_root / plugin.get("doc", "README.md")).resolve()
    local_doc = target_doc.is_relative_to(target_root) and "://" not in plugin.get("doc", "")
    if local_doc and target_doc.is_file():
        old_strings.add(target_doc.read_text(encoding="utf-8"))

    refreshed = "implements" not in entry
    changed = contract_of(export) != contract_of(entry)
    if refreshed:
        # Replace parsed top-level keys instead of appending YAML blocks: an exported deployment would otherwise
        # coexist with the catalog's block, and regex slicing cannot safely handle flow mappings or literal text.
        # The contract stays source-owned; an existing entry's deployment settings stay catalog-owned.
        document = dict(export)
        document["plugin"] = plugin
        document["deployment"] = deployment
        text = dump(document)
        unlisted = []
    else:
        unlisted = refresh_listed(entry, export)
        require_reviewed_omissions(entry, export, source_root)
        entry["plugin"] = plugin
        entry["deployment"] = deployment
        head = "".join(l for l in entry_text.splitlines(True) if l.startswith("#"))  # leading comment header
        text = head + dump(entry)
    if first_release:
        target = Path(path).parent
        target.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(doc, target / "README.md")
        locale_target = target / "locales"
        locale_target.mkdir(parents=True, exist_ok=True)
        for filename, translations in source_locales.items():
            (locale_target / filename).write_text(
                json.dumps(translations, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    else:
        # New translations, including usage markdown, ship with every release.
        # Keep catalog-only translations for catalog-owned descriptions and notes.
        source_doc = (source_root / export.get("plugin", {}).get("doc", "docs/" + a.plugin + ".md")).resolve()
        replace_doc = local_doc and source_doc.is_relative_to(source_root) and source_doc.is_file()
        current_strings = display_strings(yaml.safe_load(text))
        current_doc = source_doc if replace_doc else target_doc
        if local_doc and current_doc.is_file():
            current_strings.add(current_doc.read_text(encoding="utf-8"))
        retired = old_strings - current_strings
        existing_locales = local_locales(target_root)
        if replace_doc:
            target_doc.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(source_doc, target_doc)
        target = target_root / "locales"
        for filename in sorted(source_locales.keys() | existing_locales.keys()):
            old_translation = existing_locales.get(filename)
            merged = dict(old_translation or {})
            # Catalog-owned metadata may differ from source labels/descriptions.
            # Only import translations actually referenced by the resulting entry.
            merged.update({key: value for key, value in source_locales.get(filename, {}).items()
                           if key in current_strings})
            for key in retired:
                merged.pop(key, None)
            if merged != old_translation:
                target.mkdir(parents=True, exist_ok=True)
                (target / filename).write_text(json.dumps(merged, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    for origin, destination in icon_assets:
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(origin, destination)
    Path(path).write_text(text, encoding="utf-8")
    print(json.dumps({"previous": previous, "version": a.version, "contract_refreshed": refreshed, "contract_changed": changed,
                      "unlisted_inputs": unlisted}))


def dump_deployment_in_place(text, deployment):
    """Replaces the top-level deployment block of an entry kept otherwise as it is."""
    block = dump({"deployment": deployment})
    text, n = re.subn(r"(?m)^deployment:\n(?:[ \t]+.*\n|\n(?=[ \t]))*", block, text, count=1)
    return text if n == 1 else text.rstrip("\n") + "\n" + block


if __name__ == "__main__":
    main()
