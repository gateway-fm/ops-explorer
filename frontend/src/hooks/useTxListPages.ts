import { useMemo } from 'react';
import { useInfiniteQuery } from '@tanstack/react-query';
import type { ListPage } from '../lib/api';

// One of a transaction's lists (token transfers, logs, internal calls), read a page
// at a time: the first page on mount, each further page when loadMore is called.
// `viewer` scopes the cache (the signed-in user and the View as session): each
// viewer gets its own redaction of the list. Null while the session is not
// known yet: nothing is read until it is.
export function useTxListPages<T>(
  kind: 'transfers' | 'logs' | 'internal',
  hash: string | undefined,
  viewer: readonly (string | null)[] | null,
  fetchPage: (hash: string, cursor: string | null) => Promise<ListPage<T>>,
) {
  const q = useInfiniteQuery({
    queryKey: ['transaction-' + kind, hash, ...(viewer ?? [])],
    queryFn: ({ pageParam }) => fetchPage(hash!, pageParam),
    initialPageParam: null as string | null,
    getNextPageParam: (last) => last.nextCursor ?? undefined,
    enabled: !!hash && viewer !== null,
    retry: false,
  });
  const rows = useMemo(() => q.data?.pages.flatMap((p) => p.items), [q.data]);
  return {
    rows,
    hasMore: q.hasNextPage,
    loadingMore: q.isFetchingNextPage,
    loadMoreFailed: q.isFetchNextPageError,
    historyPruned: q.data?.pages.some((p) => p.historyPruned) ?? false,
    loadMore: () => { void q.fetchNextPage(); },
  };
}

// The count shown for a list read so far: "50+" while more pages remain.
export function listCount(n: number, hasMore: boolean): string {
  return hasMore ? `${n}+` : String(n);
}
