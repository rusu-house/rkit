def format_sales(rows):
    lines = []
    for row in rows:
        if row.get("amount") is None:
            continue
        name = row["name"].strip()
        amount = round(row["amount"], 2)
        lines.append(f"{name}: {amount:,.2f}")
    return "\n".join(lines)


def format_refunds(rows):
    lines = []
    for row in rows:
        if row.get("amount") is None:
            continue
        name = row["name"].strip()
        amount = round(-row["amount"], 2)
        lines.append(f"{name}: {amount:,.2f}")
    return "\n".join(lines)
