import type { ReactNode } from "react";

export interface Column<T> {
  key: string;
  /** header 可以是纯文本，也可以是带排序按钮等交互的表头节点。 */
  header: ReactNode;
  render: (row: T) => ReactNode;
  className?: string;
}

export function Table<T>({
  columns,
  rows,
  rowKey,
  empty,
  footer,
}: {
  columns: Column<T>[];
  rows: T[];
  rowKey: (row: T) => string | number;
  empty?: ReactNode;
  /** footer 是合计行（<tr> 内的单元格），随表头列宽对齐。 */
  footer?: ReactNode;
}) {
  if (rows.length === 0) return <>{empty}</>;
  return (
    <div className="overflow-hidden rounded-2xl border border-line bg-surface shadow-card">
      <div className="overflow-x-auto">
        <table className="min-w-full divide-y divide-line text-sm">
          <thead className="bg-surface-muted/70 text-left text-[11px] font-semibold uppercase tracking-wide text-slate-500">
            <tr>
              {columns.map((c) => (
                <th scope="col" key={c.key} className={"px-4 py-3 " + (c.className ?? "")}>
                  {c.header}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {rows.map((row) => (
              <tr key={rowKey(row)} className="transition-colors hover:bg-surface-hover/70">
                {columns.map((c) => (
                  <td key={c.key} className={"px-4 py-3 align-middle " + (c.className ?? "")}>
                    {c.render(row)}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
          {footer ? <tfoot>{footer}</tfoot> : null}
        </table>
      </div>
    </div>
  );
}
