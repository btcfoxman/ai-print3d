"""One budget for a whole workstation task, including retries and visual checks."""

from contextlib import contextmanager
from contextvars import ContextVar
from dataclasses import dataclass
import math

from surface import Review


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
