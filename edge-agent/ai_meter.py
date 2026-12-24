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
    tokens = u.get("total_tokens")
    if type(tokens) is not int:
        a = u.get("prompt_tokens", u.get("input_tokens"))
        b = u.get("completion_tokens", u.get("output_tokens"))
        if type(a) is int and type(b) is int and min(a, b) >= 0:
            tokens = a + b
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
