#!/usr/bin/env python3
"""Generate large tool-catalog eval cases for cmd/schemaeval.

Each line contains ~25 distractor/relevant tools; one target tool or no-call.
Run from repo root:
  python3 scripts/gen_catalog_eval.py > scripts/schema_eval_cases_catalog.jsonl
"""
import argparse
import json
import sys


def tool(name, desc, props, required):
    return {
        "type": "function",
        "function": {
            "name": name,
            "description": desc,
            "parameters": {
                "type": "object",
                "properties": props,
                "required": required,
                "additionalProperties": False,
            },
        },
    }


def p(t, desc=None, **kw):
    d = {"type": t}
    if desc:
        d["description"] = desc
    d.update(kw)
    return d


DISTRACTORS = [
    tool("get_weather", "Get current weather for a city.", {"city": p("string"), "unit": p("string", enum=["metric", "imperial"])}, ["city"]),
    tool("read_file", "Read a text file from the workspace.", {"path": p("string")}, ["path"]),
    tool("write_file", "Write text to a workspace file.", {"path": p("string"), "content": p("string")}, ["path", "content"]),
    tool("list_files", "List files in a directory.", {"directory": p("string")}, ["directory"]),
    tool("search_docs", "Search local documentation for matching passages.", {"query": p("string"), "limit": p("integer")}, ["query"]),
    tool("schedule_meeting", "Create a calendar event.", {"title": p("string"), "date": p("string"), "start_time": p("string")}, ["title", "date", "start_time"]),
    tool("list_events", "List calendar events for a date.", {"date": p("string")}, ["date"]),
    tool("convert_currency", "Convert money between currencies.", {"amount": p("number"), "from": p("string"), "to": p("string")}, ["amount", "from", "to"]),
    tool("set_alarm", "Set an alarm for a number of minutes.", {"minutes": p("integer"), "label": p("string")}, ["minutes"]),
    tool("translate_text", "Translate text between languages.", {"text": p("string"), "target_language": p("string")}, ["text", "target_language"]),
    tool("summarize_page", "Summarize a web page.", {"url": p("string")}, ["url"]),
    tool("fetch_book", "Fetch book metadata by ISBN.", {"isbn": p("string")}, ["isbn"]),
    tool("list_notes", "List saved notes.", {"tag": p("string")}, []),
    tool("create_note", "Create a saved note.", {"title": p("string"), "body": p("string")}, ["title", "body"]),
    tool("delete_note", "Delete a saved note.", {"note_id": p("string")}, ["note_id"]),
    tool("search_notes", "Search saved notes.", {"query": p("string")}, ["query"]),
    tool("list_customers", "List customers in the CRM.", {"query": p("string")}, []),
    tool("update_customer", "Update a customer record.", {"customer_id": p("string"), "email": p("string")}, ["customer_id"]),
    tool("create_invoice", "Create a new invoice for a customer.", {"customer_id": p("string"), "amount": p("number")}, ["customer_id", "amount"]),
    tool("send_invoice", "Send an invoice to a customer.", {"invoice_id": p("string")}, ["invoice_id"]),
    tool("void_invoice", "Void an existing invoice.", {"invoice_id": p("string"), "reason": p("string")}, ["invoice_id", "reason"]),
    tool("check_order_status", "Check the status of an order.", {"order_id": p("string")}, ["order_id"]),
    tool("refund_order", "Refund a paid order.", {"order_id": p("string"), "amount": p("number")}, ["order_id", "amount"]),
]

TARGETS = [
    # Each entry adds one target tool to the distractor catalog.
    (
        tool("lookup_invoice", "Look up an invoice by invoice ID.", {"invoice_id": p("string")}, ["invoice_id"]),
        {
            "id": "catalog_lookup_invoice",
            "prompt": "Look up invoice INV-2048.",
            "expect": {"tool": "lookup_invoice", "arguments": {"invoice_id": "INV-2048"}},
        },
    ),
    (
        tool("cancel_order", "Cancel an order by order ID.", {"order_id": p("string"), "reason": p("string")}, ["order_id"]),
        {
            "id": "catalog_cancel_order",
            "prompt": "Cancel order ORD-991 because the customer changed their mind.",
            "expect": {"tool": "cancel_order", "arguments": {"order_id": "ORD-991"}},
        },
    ),
    (
        tool("send_email", "Send an email.", {"to": p("array", items={"type": "string"}), "subject": p("string"), "body": p("string")}, ["to", "subject"]),
        {
            "id": "catalog_send_email",
            "prompt": "Email ops@example.com with the subject Daily report.",
            "expect": {"tool": "send_email", "arguments": {"to": ["ops@example.com"], "subject": "Daily report"}},
        },
    ),
    (
        tool("lookup_customer", "Look up a customer by email or customer ID.", {"query": p("string")}, ["query"]),
        {
            "id": "catalog_lookup_customer",
            "prompt": "Find the customer with email maya@example.com.",
            "expect": {"tool": "lookup_customer", "arguments": {"query": "maya@example.com"}},
        },
    ),
]

NO_CALL = {
    "id": "catalog_no_call",
    "prompt": "What is 2 plus 2? Answer directly without calling a tool.",
    "expect": {"no_call": True},
}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--extra-tools", type=int, default=0,
                    help="add N synthetic distractor tools (for large-catalog tests)")
    args = ap.parse_args()
    distractors = list(DISTRACTORS)
    for i in range(args.extra_tools):
        distractors.append(tool(
            f"catalog_helper_{i:03d}",
            "General miscellaneous helper operation for unrelated everyday tasks.",
            {"value": p("string")},
            [],
        ))
    out = []
    for target_tool, case in TARGETS:
        tools = distractors + [target_tool]
        out.append({
            "id": case["id"],
            "prompt": case["prompt"],
            "tools": tools,
            "expect": case["expect"],
            "max_tokens": 120,
        })
    out.append({
        "id": NO_CALL["id"],
        "prompt": NO_CALL["prompt"],
        "tools": distractors,
        "expect": NO_CALL["expect"],
        "max_tokens": 120,
    })
    for c in out:
        print(json.dumps(c, separators=(",", ":")))


if __name__ == "__main__":
    main()
