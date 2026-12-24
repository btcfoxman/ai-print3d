"""One budget for a whole workstation task, including retries and visual checks."""

from contextlib import contextmanager
from contextvars import ContextVar
from dataclasses import dataclass
import gzip
import io
import json
import math
import re
from urllib.request import Request

from surface import Review


AIID = "https://api.aiid.edu.kg"


def is_aiid(url):
    return re.fullmatch(r"https://api\.aiid\.edu\.kg(?::443)?(?:/v1)?/chat/completions", url, re.I) is not None


def identify(meter, url, headers):
    if not is_aiid(url) or not headers:
        return
    for key in ("X-Oneapi-Request-Id", "X-New-Api-Request-Id", "X-Request-ID", "Request-Id"):
        value = headers.get(key)
        # AIID uses a UTC timestamp, fractional seconds, build ID and random suffix.
        if isinstance(value, str) and re.fullmatch(r"[0-9]{15,23}[a-zA-Z0-9]{16}", value):
            meter["aiidRequest"] = value
            return


def statement(opener, key, targets):
    """Only return exact matches. Never persist the token's statement or other metadata."""
    def read(path):
        headers = {"User-Agent": "Print3D/1.0", "Accept-Encoding": "gzip"}
        if path == "log/token":
            headers["Authorization"] = "Bearer " + key
        with opener.open(Request(AIID + "/api/" + path, headers=headers), timeout=6) as reply:
            raw = reply.read((12 << 20) + 1)
            if reply.status != 200 or len(raw) > 12 << 20:
                raise ValueError("invalid billing response")
            if reply.headers.get("Content-Encoding") == "gzip":
                with gzip.GzipFile(fileobj=io.BytesIO(raw)) as stream:
                    raw = stream.read((12 << 20) + 1)
                if len(raw) > 12 << 20:
                    raise ValueError("invalid billing response")
            envelope = json.loads(raw)
            if envelope.get("success") is not True:
                raise ValueError("statement unavailable")
            return envelope["data"]

    status = read("status")
    unit = status.get("quota_per_unit")
    currency = status.get("quota_display_type")
    rate = 1
    if currency == "CUSTOM":
        currency = status.get("custom_currency_symbol")
        rate = status.get("custom_currency_exchange_rate")
    elif currency == "CNY":
        rate = status.get("usd_exchange_rate")
    elif currency != "USD":
        raise ValueError("unknown billing unit")
    if (currency not in ("💎", "CNY", "USD", "EUR")
            or type(unit) not in (int, float) or not 0 < unit <= 10**12 or int(unit) != unit
            or type(rate) not in (int, float) or not 0 < rate <= 10**8):
        raise ValueError("unknown billing unit")
    logs = read("log/token")
    if not isinstance(logs, list):
        raise ValueError("invalid statement")
    totals = {}
    debited = set()
    for row in logs:
        rid = row.get("request_id")
        kind = row.get("type")
        if rid not in targets or kind not in (2, 6):
            continue
        quota = row.get("quota")
        if type(quota) is not int or not 0 <= quota <= 10**13:
            raise ValueError("invalid billing quota")
        bill = totals.setdefault(rid, dict(unit=int(unit), rate=rate, currency=currency,
                                           debit=0, refund=0, tokens=0))
        if kind == 6:
            bill["refund"] += quota
            continue
        debited.add(rid)
        bill["debit"] += quota
        for field in ("prompt_tokens", "completion_tokens"):
            n = row.get(field)
            if type(n) is int and 0 <= n < 10**9:
                bill["tokens"] += n
    return {rid: b for rid, b in totals.items()
            if rid in debited and b["refund"] <= b["debit"]}


class BudgetStop(Review):
    pass


def usage(value, headers):
    result = {}
    if not isinstance(value, dict):
        value = {}
    u = value.get("usage")
    if not isinstance(u, dict):
        u = {}
    # Keep counters separate from the truncated diagnostic message. Do not copy
    # arbitrary provider metadata or prompts into the long-lived usage ledger.
    fields = (
        "total_tokens",
        "prompt_tokens",
        "input_tokens",
        "output_tokens",
        "completion_tokens",
        "cached_tokens",
        "cache_read_input_tokens",
        "cache_read_tokens",
        "prompt_cache_hit_tokens",
        "cache_creation_input_tokens",
        "cache_creation_tokens",
        "cache_write_tokens",
    )
    counts = {k: u[k] for k in fields if type(u.get(k)) is int and 0 <= u[k] <= 10**9}
    for key in ("prompt_tokens_details", "input_tokens_details"):
        detail = u.get(key)
        if isinstance(detail, dict):
            counts[key] = {
                k: detail[k]
                for k in fields
                if type(detail.get(k)) is int and 0 <= detail[k] <= 10**9
            }
    if counts:
        result["counts"] = counts
    tokens = u.get("total_tokens")
    if type(tokens) is not int:
        a = u.get("prompt_tokens", u.get("input_tokens"))
        b = u.get("completion_tokens", u.get("output_tokens"))
        if type(a) is int and type(b) is int and min(a, b) >= 0:
            tokens = a + b
            if "prompt_tokens" not in u:
                tokens += counts.get("cache_read_input_tokens", 0) + counts.get(
                    "cache_creation_input_tokens", 0
                )
    if type(tokens) is int and 0 <= tokens <= 10**9:
        result["tokens"] = tokens
    currency = u.get("currency") or value.get("currency")
    usd = headers.get("X-LiteLLM-Response-Cost") or u.get(
        "cost_usd", value.get("cost_usd")
    )
    cost = u.get("cost", value.get("cost"))
    if usd is not None:
        cost, currency = usd, "USD"
    try:
        amount = float(cost)
        if (
            math.isfinite(amount)
            and 0 <= amount < 1e7
            and currency in ("USD", "CNY", "EUR", "💎")
        ):
            result.update(amount=amount, currency=currency)
    except (ValueError, TypeError, OverflowError):
        pass
    return result


@dataclass
class Budget:
    limit: int
    used: int = 0
    unknown: bool = False
    round: int = 0

    def before(self, body):
        if not self.limit:
            return body
        if self.unknown:
            raise BudgetStop("上游未提供完整 Token 用量，已暂停后续调用")
        left = self.limit - self.used
        if left <= 0:
            raise BudgetStop("已达到本次精修 Token 限额")
        # The compatible API limits output only. Input is billed at response time.
        return dict(body, max_tokens=min(left, 4096))

    def charge(self, meter):
        if not meter.get("tokens"):
            self.unknown = True
        self.used += meter.get("tokens", 0)
        meter["round"] = self.round


active = ContextVar("ai_meter", default=None)


@contextmanager
def scope(task):
    token = active.set(
        Budget(task.get("tokenLimit", 0) if task["step"] == "refine" else 0)
    )
    try:
        yield
    finally:
        active.reset(token)
