export const toURLSearchParams = (search: Record<string, unknown>): URLSearchParams => {
  const params = new URLSearchParams();

  Object.entries(search).forEach(([key, value]) => {
    if (Array.isArray(value)) {
      value.forEach((item) => params.append(key, String(item)));
      return;
    }

    if (value !== undefined && value !== null) {
      params.set(key, String(value));
    }
  });

  return params;
};

export const toSearchRecord = (
  searchParams: URLSearchParams
): Record<string, string | string[]> => {
  const search: Record<string, string | string[]> = {};

  searchParams.forEach((value, key) => {
    const current = search[key];
    search[key] = Array.isArray(current)
      ? [...current, value]
      : current === undefined
        ? value
        : [current, value];
  });

  return search;
};
