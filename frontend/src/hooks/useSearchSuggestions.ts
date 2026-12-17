import { useEffect, useState } from 'react';
import { api } from '../lib/api';
import type { SearchSuggestion } from '../lib/api';
import { directSuggestion } from '../lib/searchDirect';
import { useViewerKey } from '../lib/viewerIdentity';

// useSearchSuggestions drives the suggestion dropdown of every search box (the
// Home SearchBar and the Layout search).
//
// - A complete address, tx hash or block number is offered straight away,
//   without waiting for the indexer lookup, and stays offered if it fails.
// - The lookup is debounced and cancelled when the search text or viewer changes.
export function useSearchSuggestions(search: string) {
  const viewerKey = useViewerKey();
  const [result, setResult] = useState<{ viewerKey: string; suggestions: SearchSuggestion[] } | null>(null);
  const [open, setOpen] = useState(false);
  const [selectedIndex, setSelectedIndex] = useState(-1);
  const suggestions = result?.viewerKey === viewerKey ? result.suggestions : [];

  useEffect(() => {
    const q = search.trim();
    if (!q) {
      // eslint-disable-next-line react-hooks/set-state-in-effect -- clearing suggestions when search is empty
      setResult(null);
      setOpen(false);
      setSelectedIndex(-1);
      return;
    }

    const direct = directSuggestion(q);
    setResult(direct ? { viewerKey, suggestions: [direct] } : null);
    setOpen(!!direct);
    setSelectedIndex(-1);

    const controller = new AbortController();
    const timer = setTimeout(async () => {
      try {
        const response = await api.searchSuggestions(q, controller.signal);
        if (controller.signal.aborted) return;
        const found = response.suggestions || [];
        const merged =
          direct && !found.some((s) => s.type === direct.type && s.value.toLowerCase() === direct.value.toLowerCase())
            ? [direct, ...found]
            : found;
        setResult({ viewerKey, suggestions: merged });
        setOpen(merged.length > 0);
        setSelectedIndex(-1);
      } catch (err) {
        if (controller.signal.aborted) return;
        // The direct suggestion (if any) set above is still the right answer.
        console.error('Search suggestions error:', err);
      }
    }, 150);

    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [search, viewerKey]);

  const clear = () => {
    setResult(null);
    setOpen(false);
    setSelectedIndex(-1);
  };

  return { suggestions, open, setOpen, selectedIndex, setSelectedIndex, clear };
}
