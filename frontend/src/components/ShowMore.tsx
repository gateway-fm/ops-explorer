// A transaction's token transfers, logs and internal calls are fetched a page at a
// time: a transaction with thousands of rows costs one page until the reader asks
// for more.
export function ShowMore({ hasMore, loading, failed, pruned, onMore, testId }: {
  hasMore: boolean;
  loading: boolean;
  failed?: boolean;
  // The list ended because older history was pruned from the explorer's index.
  pruned?: boolean;
  onMore: () => void;
  testId: string;
}) {
  if (!hasMore) {
    if (!pruned) return null;
    return (
      <p className="text-sm text-neutral-500" data-testid={`${testId}-pruned`}>
        Older entries are no longer kept in the explorer&apos;s index, so this list may be incomplete.
      </p>
    );
  }
  return (
    <div className="flex items-center gap-3 self-start">
      <button type="button" className="btn-secondary text-sm" onClick={onMore} disabled={loading} data-testid={testId}>
        {loading ? 'Loading…' : failed ? 'Try again' : 'Show more'}
      </button>
      {failed && !loading && (
        <span className="text-sm text-error-600" role="alert" data-testid={`${testId}-error`}>
          The next rows could not be loaded.
        </span>
      )}
    </div>
  );
}
