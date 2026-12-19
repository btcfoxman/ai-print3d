export type Edition = {
  people: number;
  sku: string;
  zh: string;
  en: string;
  height: number;
  width: number;
  depth: number;
  cny: number;
  usd: number;
};

export function EditionPicker({
  items,
  value,
  choose,
  cn,
  support,
}: {
  items: Edition[];
  value: Edition;
  choose: (n: number) => void;
  cn: boolean;
  support: string;
}) {
  return (
    <div className="editions">
      <div className="edition-heading">
        <b>{cn ? "选择人数" : "People in your portrait"}</b>
        {support && (
          <a href={`mailto:${support}?subject=Print3D%207%2B`}>
            {cn ? "7 人及以上，咨询定制" : "7+ people? Contact us"} ↗
          </a>
        )}
      </div>
      <div
        role="group"
        aria-label={cn ? "人数" : "People"}
        className="edition-options"
      >
        {items.map((p) => (
          <button
            key={p.sku}
            type="button"
            onClick={() => choose(p.people)}
            aria-pressed={value.sku === p.sku}
          >
            {p.people}
            {cn ? " 人" : ""}
          </button>
        ))}
      </div>
      <small aria-live="polite">
        {cn ? value.zh : value.en} ·{" "}
        {cn ? `约 ${value.height / 10} cm 高` : `${value.height / 10} cm tall`}{" "}
        ·{" "}
        {value.people === 6
          ? cn
            ? "前后各三人错排"
            : "Two staggered rows"
          : cn
            ? `底座宽 ${value.width / 10} cm`
            : `${value.width / 10} cm base`}
      </small>
    </div>
  );
}
