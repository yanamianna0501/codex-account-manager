"""Lossless edits of root scalar fields and private, versioned backups."""
import hashlib
import json
import os
import re
import tomllib
from contextlib import ExitStack
from datetime import datetime, timezone

from .paths import (Forbidden, atomic_write, check_name, file_lock, private_dir,
                    read_text, real_directory, regular, validate_slot)

FIELDS = ("cli_auth_credentials_store", "model", "model_reasoning_effort",
          "service_tier", "model_provider")
BACKUP = re.compile(r"[0-9]{8}T[0-9]{6}\.[0-9]{6}Z\.toml")


class Conflict(Exception):
    pass


def _revision(raw):
    return hashlib.sha256(raw.encode()).hexdigest()


def summary(raw):
    doc = tomllib.loads(raw)
    quick = {k: doc.get(k) if isinstance(doc.get(k), str) else None for k in FIELDS}
    providers = doc.get("model_providers")
    provider = providers.get(quick["model_provider"]) if isinstance(providers, dict) else None
    allowed = ("name", "base_url", "wire_api", "requires_openai_auth", "supports_websockets")
    details = {k: provider[k] for k in allowed if isinstance(provider.get(k), (bool, str))} if isinstance(provider, dict) else {}
    sections = {k: len(v) for k, v in doc.items() if k != "model_providers"
                and (isinstance(v, dict) or isinstance(v, list) and v and isinstance(v[0], dict))}
    return dict(quick=quick, provider=details, sections=sections, sectionCount=len(sections))


def _literal(value):
    if not isinstance(value, str) or any(ord(ch) < 32 or ord(ch) == 127 for ch in value):
        raise ValueError("配置值必须是单行字符串")
    return json.dumps(value, ensure_ascii=False)


def _suffix(statement):
    # A '#' in a quoted value cannot end a complete assignment.
    for match in re.finditer("#", statement):
        try:
            tomllib.loads(statement[:match.start()])
        except tomllib.TOMLDecodeError:
            continue
        return statement[len(statement[:match.start()].rstrip(" \t")):]
    return statement[len(statement.rstrip(" \t\r\n")):]


def validate_quick(changes):
    if not isinstance(changes, dict) or changes.keys() - set(FIELDS):
        raise ValueError("仅支持快捷配置字段")
    for value in changes.values():
        if value is not None:
            _literal(value)


def patch_top_level(raw, changes):
    validate_quick(changes)
    original = tomllib.loads(raw)
    expected = original.copy()
    for key, value in changes.items():
        if value is None or value == "":
            expected.pop(key, None)
        else:
            expected[key] = value
    pending = {k: v for k, v in changes.items() if original.get(k) != expected.get(k)}
    lines = raw.splitlines(keepends=True)
    result = []
    i = 0
    while i < len(lines) and pending:
        line = lines[i]
        if line.lstrip().startswith("["):
            break
        i += 1
        if not line.strip() or line.lstrip().startswith("#"):
            result.append(line)
            continue
        # Parse complete logical assignments, including multiline strings and arrays.
        while True:
            try:
                item = tomllib.loads(line)
                break
            except tomllib.TOMLDecodeError:
                if i >= len(lines):
                    raise
                line += lines[i]
                i += 1
        key = next(iter(item))
        if key not in pending:
            result.append(line)
            continue
        if not isinstance(item[key], str):
            raise ValueError(f"{key} 不是字符串，请使用原始编辑器")
        value = pending.pop(key)
        suffix = _suffix(line)
        if value:
            prefix = re.match(r".*?=[ \t]*", line).group()
            result.append(prefix + _literal(value) + suffix)
        elif "#" in suffix:
            result.append(re.match(r"[ \t]*", line).group() + suffix.lstrip(" \t"))
    newline = "\r\n" if "\r\n" in raw else "\n"
    additions = [f"{k} = {_literal(v)}{newline}" for k, v in pending.items() if v]
    if additions:
        if result and not result[-1].endswith("\n"):
            result.append(newline)
        result.extend(additions)
    output = "".join(result + lines[i:])
    if tomllib.loads(output) != expected:
        raise ValueError("无法安全修改，请使用原始编辑器")
    return output


class ConfigStore:
    def __init__(self, paths):
        self.paths = paths

    def _folder(self, slot):
        root = private_dir(self.paths.manager)
        return private_dir(private_dir(root / "config-backups") / validate_slot(slot))

    def existing_backups(self, slot):
        root = self.paths.manager / "config-backups"
        folder = root / validate_slot(slot)
        check_name(folder)
        for path in (self.paths.manager, root, folder):
            if not os.path.lexists(path):
                return None
            real_directory(path, self.paths.slot_home("acc1"))
        return folder

    def prepare_migration(self, slot, target):
        source = self.existing_backups(slot)
        dest = self.existing_backups(target)
        if not source:
            return
        files = list(source.iterdir()) if dest else []
        for path in files:
            regular(path)

        def migrate():
            if self.existing_backups(slot) != source or self.existing_backups(target) != dest:
                raise Forbidden("备份目录已变化，请刷新后重试")
            if not dest:
                os.rename(source, source.with_name(target))
            else:
                self._merge_backups(source, dest, files)

        return migrate

    @staticmethod
    def _merge_backups(source, dest, files):
        # A deleted slot can leave history behind. Never overwrite that history,
        # even if two backup timestamps coincide.
        with ExitStack() as rollback:
            for path in files:
                output = dest / path.name
                if path.name == ".lock" and regular(output):
                    continue
                while True:
                    try:
                        os.link(path, output, follow_symlinks=False)
                        rollback.callback(output.unlink)
                        break
                    except FileExistsError:
                        stamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%S.%fZ")
                        output = dest / (stamp + ".toml" if BACKUP.fullmatch(path.name)
                                         else stamp + "-" + path.name)
            rollback.pop_all()
        for path in files:
            path.unlink()
        source.rmdir()

    def _config(self, slot):
        return self.paths.require_home(slot) / "config.toml"

    def credentials_store(self, slot):
        return self.get(slot, full=False)["quick"].get("cli_auth_credentials_store")

    def preview_quick(self, slot, changes):
        raw = read_text(self._config(slot))
        patched = patch_top_level(raw, changes)
        before, after = summary(raw)["quick"], summary(patched)["quick"]
        diffs = [dict(key=key, before=before[key], after=after[key],
                      action="delete" if after[key] is None else "set")
                 for key in changes if before[key] != after[key]]
        return dict(slot=slot, ok=True, changed=raw != patched, revision=_revision(raw),
                    diffs=diffs, error=None)

    def list_backups(self, slot):
        return sorted((p.name for p in self._folder(slot).iterdir()
                       if BACKUP.fullmatch(p.name) and not p.is_symlink() and regular(p)), reverse=True)

    def get(self, slot, *, full=True):
        raw = read_text(self._config(slot))
        try:
            result = summary(raw)
        except tomllib.TOMLDecodeError as error:
            result = dict(quick={}, sections={}, provider={}, error=str(error))
        if full:
            result.update(raw=raw, revision=_revision(raw), backups=self.list_backups(slot))
        return result

    def _save(self, slot, transform, revision):
        folder = self._folder(slot)
        with file_lock(folder / ".lock"):
            path = self._config(slot)
            before = read_text(path)
            if revision is not None and _revision(before) != revision:
                raise Conflict("配置已被修改，请重新打开配置后再保存")
            after = transform(before)
            if not isinstance(after, str):
                raise ValueError("请输入 TOML 文本")
            tomllib.loads(after)
            backup = None
            if before != after or not regular(path):
                if regular(path):
                    backup = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%S.%fZ.toml")
                    atomic_write(folder / backup, before)
                atomic_write(path, after)
                for old in self.list_backups(slot)[20:]:
                    (folder / old).unlink(missing_ok=True)
            return dict(self.get(slot), backup=backup)

    def update_quick_config(self, slot, changes, revision=None):
        return self._save(slot, lambda raw: patch_top_level(raw, changes), revision)

    def update_raw_config(self, slot, raw, revision=None):
        return self._save(slot, lambda _: raw, revision)

    def restore_backup(self, slot, filename, revision=None):
        if not isinstance(filename, str) or not BACKUP.fullmatch(filename):
            raise ValueError("备份文件名无效")

        def restore(_):
            value = read_text(self._folder(slot) / filename, None)
            if value is None:
                raise FileNotFoundError("备份不存在")
            return value

        return self._save(slot, restore, revision)
