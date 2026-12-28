import type { BrandIcon } from "@/lib/brandIcons";

/** EntityIcon 在名称左侧渲染固定的品牌图标底片，不修改原始 SVG。 */
export function EntityIcon({ icon, className = "" }: { icon: BrandIcon; className?: string }) {
  return (
    <span
      className={
        "inline-flex h-5 w-5 shrink-0 items-center justify-center rounded bg-white p-0.5 ring-1 ring-black/10 " +
        className
      }
    >
      <img
        src={icon.src}
        alt=""
        aria-hidden="true"
        data-brand-icon={icon.key}
        className="h-full w-full object-contain"
      />
    </span>
  );
}
