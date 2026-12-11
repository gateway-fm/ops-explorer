// A transaction's token transfers, logs and internal calls are fetched a page at a
// time: a transaction with thousands of rows costs one page until the reader asks
// for more.
export function ShowMore({ hasMore, loading, onMore, testId }: { hasMore: boolean; loading: boolean; onMore: () => void; testId: string }) {
  if (!hasMore) return null;
  return (
    <button type="button" className="btn-secondary self-start text-sm" onClick={onMore} disabled={loading} data-testid={testId}>
      {loading ? 'Loading…' : 'Show more'}
    </button>
  );
}
