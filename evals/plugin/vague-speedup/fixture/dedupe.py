import csv
import sys


def unique_emails(path):
    seen = []
    with open(path, newline="") as f:
        for row in csv.DictReader(f):
            email = row["email"].strip().lower()
            if email not in seen:
                seen.append(email)
    return seen


if __name__ == "__main__":
    for email in unique_emails(sys.argv[1]):
        print(email)
