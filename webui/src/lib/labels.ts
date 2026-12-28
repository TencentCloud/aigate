/**
 * uniqueLabels 给重复的展示名依次补充二级名称与稳定标识，避免同名行无法区分。
 * 二级名称只在有助于区分时展示；仍重复时回退为「基础名 (#标识)」。
 */
export function uniqueLabels<T>(
  rows: readonly T[],
  primary: (row: T) => string,
  secondary: (row: T) => string = () => "",
  identifier: (row: T) => string = () => "",
): string[] {
  const base = rows.map((row) => primary(row));
  const baseCounts = new Map<string, number>();
  base.forEach((label) => baseCounts.set(label, (baseCounts.get(label) ?? 0) + 1));
  const extended = rows.map((row, index) => {
    const name = base[index];
    if ((baseCounts.get(name) ?? 0) <= 1) return name;
    const extra = secondary(row);
    return extra && extra !== name ? name + " · " + extra : name;
  });
  const counts = new Map<string, number>();
  extended.forEach((label) => counts.set(label, (counts.get(label) ?? 0) + 1));
  return extended.map((label, index) => {
    if ((counts.get(label) ?? 0) <= 1) return label;
    const id = identifier(rows[index]);
    return id ? base[index] + " (#" + id + ")" : label;
  });
}
