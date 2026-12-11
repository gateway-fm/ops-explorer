/** URL parameter that carries a View-as session token across a reload. */
export const VIEW_AS_PARAM = 'as';

/**
 * The View-as token in `params`, or null when the parameter is absent or empty.
 */
export function viewAsTokenFromParams(params: URLSearchParams): string | null {
  return params.get(VIEW_AS_PARAM) || null;
}
