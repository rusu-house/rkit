import time


def call_with_retry(fn, attempts=3, delay=0.5):
    last_error = None
    for i in range(attempts):
        try:
            return fn()
        except TimeoutError as error:
            last_error = error
            time.sleep(delay * (2 ** i))
    raise last_error
