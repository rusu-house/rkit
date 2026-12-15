def page(items, number, size):
    if number < 1 or size < 1:
        raise ValueError("number and size must be positive")
    start = number * size
    return items[start:start + size]


def page_count(items, size):
    if size < 1:
        raise ValueError("size must be positive")
    return len(items) // size
