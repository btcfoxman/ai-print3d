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

// Front elevation for each group size. The six-person layout uses two rows.
export function GroupStudy({ item, cn }: { item: Edition; cn: boolean }) {
  const n = item.people,
    six = n === 6;
  const spacing = [0, 0, 157, 131, 107, 93, 130][n];
  const scale = [0, 0, 1.15, 1.04, 0.94, 0.82, 0.92][n];
  return (
    <svg
      className="group-study"
      viewBox="0 0 600 550"
      role="img"
      aria-label={cn ? item.zh + "排布示意" : item.en + " layout"}
    >
      <rect width="600" height="550" fill="#e3e6db" />
      <circle cx="300" cy="247" r="204" fill="#f6f2e8" />
      <path
        d="M45 471H555M45 462V480M555 462V480"
        stroke="#839388"
        fill="none"
      />
      <text textAnchor="middle" x="300" y="496" fontSize="14" fill="#41584c">
        {item.width} mm
      </text>
      <g
        stroke="#274939"
        strokeWidth="3.3"
        fill="white"
        strokeLinejoin="round"
        strokeLinecap="round"
      >
        <path d="M45 384V421Q46 455 300 455T555 421V384Z" />
        <ellipse cx="300" cy="384" rx="255" ry="32" />
        {Array.from({ length: n }, (_, i) => {
          const front = six && i >= 3;
          const x =
            300 +
            (six ? (i % 3) - 1 : i - (n - 1) / 2) * spacing +
            (six ? (front ? 31 : -31) : 0);
          const y =
            (six ? (front ? 400 : 375) : 387) - Math.abs(x - 300) * 0.035;
          const size =
            scale * (front ? 0.69 : 1) * (i === 1 || i === 4 ? 0.93 : 1);
          const long = i % 3 === 1;
          return (
            <g key={i} transform={`translate(${x} ${y}) scale(${size})`}>
              <path d="M-37 -126L-35 -21Q-56 -5 -37 0H-8L0 -98L8 0H37Q54 -7 35 -21L37 -126Z" />
              <path d="M-34 -22H-9M34 -22H9" />
              <path d="M-20 -194Q-50 -188 -53 -132Q-53 -107 -36 -116L-35 -175L-40 -104H40L35 -175L36 -116Q53 -107 53 -132Q50 -188 20 -194Z" />
              <path d="M-23 -194Q0 -157 23 -194M-17 -200V-186Q0 -165 17 -186V-200" />
              {long && (
                <path d="M-49 -249Q-66 -159 -50 -169L-28 -184H27L50 -169Q67 -159 49 -249Z" />
              )}
              <rect x="-47" y="-283" width="94" height="90" rx="43" />
              <path
                d={
                  long
                    ? "M-48 -226C-64 -310 57 -322 48 -224Q30 -228 12 -266Q-6 -240 -48 -226Z"
                    : i % 3 === 0
                      ? "M-47 -231Q-62 -265 -41 -278L-46 -293Q-19 -284 7 -296Q64 -298 46 -234L32 -264Q-4 -249 -32 -256Z"
                      : "M-48 -229Q-68 -267 -45 -272Q-36 -306 -12 -290Q16 -309 26 -287Q59 -286 46 -232L24 -257Q7 -247 -8 -259Q-39 -240 -39 -253Z"
                }
              />
              <path
                d="M-18 -232V-228M18 -232V-228M-7 -214Q0 -208 7 -214"
                strokeWidth="4"
              />
              {i % 3 === 2 && (
                <path d="M-35 -240H-5V-227Q-19 -208 -35 -227ZM5 -240H35V-227Q20 -208 5 -227ZM-5 -235H5" />
              )}
            </g>
          );
        })}
      </g>
      <text
        x="300"
        y="438"
        fill="#294735"
        fontFamily="Georgia,serif"
        fontSize="17"
        textAnchor="middle"
        letterSpacing="4"
      >
        TOGETHER
      </text>
    </svg>
  );
}
