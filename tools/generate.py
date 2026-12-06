#!/usr/bin/env python3
"""Regenerate all Go wire models and named operations from the pinned schema."""
import argparse
import copy
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
SPEC = ROOT / "spec/outline.json"
SPEC_SHA256 = "b80651c70b8fce3bdc7a6d49c92bf2ae9a9d8667bfea55b12e913e5bc3d79963"
GENERATOR = "github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.7.0"
STRING = {"type": "string"}
INTEGER = {"type": "integer"}


def ref(name):
    return {"$ref": "#/components/schemas/" + name}


def array(item):
    return {"type": "array", "items": item}


def obj(**properties):
    return {"type": "object", "properties": properties}


def success_schema(endpoint):
    return endpoint["responses"]["200"]["content"]["application/json"]["schema"]


def apply_tag_corrections(document):
    """Keep the source file pristine. All behavioral overrides target v1.13.0."""
    models = document["components"]["schemas"]
    paths = {path[1:]: item["post"] for path, item in document["paths"].items()}
    models["Comment"]["properties"]["resolvedBy"] = {"allOf": [ref("User")], "nullable": True}
    models["Pagination"] = obj(limit=INTEGER, offset=INTEGER)
    models["PageInfo"] = obj(limit=INTEGER, offset=INTEGER, total=INTEGER, nextPath=STRING)
    models["Attachment"]["properties"]["id"] = STRING
    models["Document"]["properties"]["revision"] = INTEGER
    models["Invite"]["required"] = ["email", "name", "role"]
    models["Auth"]["properties"].update(groups=array(ref("Group")), availableTeams=array(obj(
        id=STRING, name=STRING, url=STRING, avatarUrl=STRING, isSignedIn={"type": "boolean"})))
    for operation in ("collections.add_group", "collections.group_memberships"):
        props = success_schema(paths[operation])["properties"]["data"]["properties"]
        del props["collectionGroupMemberships"]
        props["groupMemberships"] = array(ref("GroupMembership"))
    for name, data in [
        ("pins.list", obj(pins=array(ref("Pin")), documents=array(ref("Document")))),
        ("notifications.list", obj(notifications=array(ref("Notification")), unseen=INTEGER)),
        ("notifications.update_all", obj(total=INTEGER)),
        ("shares.info", obj(shares=array(ref("Share")), sharedTree=ref("NavigationNode"),
                            team=ref("Team"), collection=ref("Collection"), document=ref("Document"))),
    ]:
        success_schema(paths[name])["properties"]["data"] = data
    success_schema(paths["users.invite"])["properties"]["data"]["properties"]["unsent"] = array(ref("Invite"))
    # Tagged handlers return Markdown text for a JSON revision export and
    # acknowledge collection imports without a FileOperation envelope.
    success_schema(paths["revisions.export"])["properties"]["data"] = STRING
    imported = success_schema(paths["collections.import"])["properties"]
    imported.pop("data", None)
    imported["success"] = {"type": "boolean"}
    conf = success_schema(paths["auth.config"])["properties"]["data"]["properties"]
    conf["providers"] = array(obj(id=STRING, name=STRING, authUrl=STRING))
    conf["logo"] = STRING
    for s in paths["revisions.list"]["requestBody"]["content"]["application/json"]["schema"]["allOf"]:
        if "documentId" in s.get("properties", {}):
            s["required"] = ["documentId"]

    def request(operation):
        return paths[operation]["requestBody"]["content"]["application/json"]["schema"]

    # Omitted fields on PATCH-style RPCs have semantics distinct from a
    # zero value. Use pointers so zero values never change a group or share.
    for operation, field in [
        ("attachments.create", "contentType"),
        ("groups.update", "name"),
        ("groups.info", "id"),
        ("revisions.info", "id"),
        ("users.info", "id"),
        ("users.delete", "id"),
        ("shares.update", "published"),
    ]:
        request(operation)["required"].remove(field)
    for operation in ["shares.create", "shares.update"]:
        properties = request(operation)["properties"]
        properties.update({name: {"type": "boolean"} for name in
            ["published", "allowIndexing", "allowSubscriptions", "showLastUpdated",
             "showTOC", "includeChildDocuments"]})
        properties["urlId"] = {"type": "string", "nullable": operation == "shares.update"}
    request("shares.info")["properties"]["collectionId"] = STRING
    request("groups.info")["properties"]["externalId"] = STRING
    for operation in ["groups.create", "groups.update"]:
        request(operation)["properties"].update(description=STRING, externalId=STRING,
                                               disableMentions={"type": "boolean"})
    request("revisions.info")["properties"]["documentId"] = STRING
    request("users.delete")["properties"]["code"] = STRING
    request("attachments.create")["properties"]["id"] = STRING

    request("auth.delete")["x-go-type"] = "struct{}"

    for operation in ["collections.export", "collections.export_all"]:
        request(operation)["properties"]["includeAttachments"] = {"type": "boolean"}
    request("collections.export_all")["properties"]["includePrivate"] = {"type": "boolean"}

    models["OAuthClientClientType"] = models["OAuthClient"]["properties"]["clientType"]
    models["OAuthClient"]["properties"]["clientType"] = ref("OAuthClientClientType")
    for operation in ["oauthClients.create", "oauthClients.update"]:
        request(operation)["properties"]["clientType"] = ref("OAuthClientClientType")
    request("oauthClients.info")["properties"]["redirectUri"] = STRING

    # The public snapshot says "documents"; the release validator accepts
    # only the literal "documents.update". Share a single type across RPCs.
    models["SubscriptionEvent"] = {"type": "string", "enum": ["documents.update"]}
    for operation in ["subscriptions.create", "subscriptions.info", "subscriptions.list"]:
        shape = request(operation)
        for part in shape.get("allOf", [shape]):
            if "event" in part.get("properties", {}):
                part["properties"]["event"] = ref("SubscriptionEvent")
    models["Subscription"]["properties"]["event"] = ref("SubscriptionEvent")
    # A published template requires a nonempty ProseMirror document. Empty
    # drafts can omit data. Marks and node attributes are editor-extensible.
    pm = {"type": "object", "x-go-type": "ProseMirrorNode"}
    for operation in ["templates.create", "templates.update"]:
        request(operation)["properties"]["data"] = pm
    models["Template"]["properties"]["data"] = pm
    presets = ["documentAttachment", "workspaceImport", "import", "avatar", "emoji"]
    models["AttachmentPreset"] = {"type": "string", "enum": presets}
    for operation in ["attachments.create", "attachments.createFromUrl"]:
        request(operation)["properties"]["preset"] = ref("AttachmentPreset")

    # The server enforces the XOR. oapi-codegen cannot compose two branch
    # schemas made exclusively of "required" entries with their parent fields.
    del paths["shares.create"]["requestBody"]["content"]["application/json"]["schema"]["oneOf"]
    models["RelationshipKind"] = {"type": "string", "enum": ["backlink", "similar"]}
    models["Relationship"] = obj(id=STRING, type=ref("RelationshipKind"), documentId=STRING,
        reverseDocumentId=STRING, userId=STRING, createdAt={"type": "string", "format": "date-time"},
        updatedAt={"type": "string", "format": "date-time"})
    for action in ("info", "list"):
        request = obj(id=STRING) if action == "info" else obj(documentId=STRING, reverseDocumentId=STRING,
            type=ref("RelationshipKind"), offset=INTEGER, limit=INTEGER)
        if action == "info":
            request["required"] = ["id"]
        data = obj(documents=array(ref("Document")))
        if action == "info":
            data["properties"]["relationship"] = ref("Relationship")
        else:
            data["properties"]["relationships"] = array(ref("Relationship"))
        result = obj(data=data, policies=array(ref("Policy")))
        if action == "list":
            result["properties"]["pagination"] = ref("PageInfo")
        name = "relationships." + action
        paths[name] = {"operationId": "relationships" + action.title(),
            "requestBody": {"content": {"application/json": {"schema": request}}},
            "responses": {"200": {"content": {"application/json": {"schema": result}}}}}
    return paths


def map_string_formats(schema):
    """Allow Outline string identifiers without a UUID parsing dependency."""
    if isinstance(schema, list):
        for item in schema:
            map_string_formats(item)
    if isinstance(schema, dict):
        if schema.get("type") == "string" and schema.get("format") in ("uuid", "date", "email"):
            schema["x-go-type"] = "string"
        for item in schema.values():
            map_string_formats(item)


def generate(destination):
    source = SPEC.read_bytes()
    if hashlib.sha256(source).hexdigest() != SPEC_SHA256:
        raise RuntimeError("unexpected spec bytes; review the upstream pin and corrections before regenerating")
    document = json.loads(source)
    paths = apply_tag_corrections(document)
    models = document["components"]["schemas"]
    methods = []
    for op, endpoint in sorted(paths.items()):
        name = endpoint["operationId"][0].upper() + endpoint["operationId"][1:]
        content = endpoint.get("requestBody", {}).get("content", {})
        if "application/json" in content:
            models[name + "Request"] = content["application/json"]["schema"]
        if op not in ("attachments.redirect", "fileOperations.redirect"):
            result = copy.deepcopy(success_schema(endpoint))
            fields = result.setdefault("properties", {})
            if "pagination" in fields:
                fields["pagination"] = ref("PageInfo")
            fields.setdefault("ok", {"type": "boolean"})
            fields.setdefault("status", INTEGER)
            models[name + "Result"] = result
        methods.append((op, name, bool(content)))

    document["paths"] = {}
    map_string_formats(models)
    with tempfile.TemporaryDirectory() as temp:
        effective = Path(temp) / "effective.json"
        effective.write_text(json.dumps(document))
        override = os.environ.get("OAPI_CODEGEN")
        command = [override] if override else ["go", "run", GENERATOR]
        subprocess.run([*command, "-config", str(ROOT / "tools/oapi.yaml"), "-o",
                        str(destination / "models.gen.go"), str(effective)], check=True)
    lines = ["// Code generated by tools/generate.py. DO NOT EDIT.", "package raw", "",
             'import ("context"; "net/http")', "",
             "// Operations returns the supported RPC names, including two v1.13.0 relationship extensions.",
             "func Operations() []string { return []string{"]
    lines.extend(f'"{op}",' for op, _, _ in methods)
    lines += ["} }", ""]
    for op, name, has_body in methods:
        if op == "documents.import":
            continue  # Multipart streaming implementation in formats.go.
        arg = ", in " + name + "Request" if has_body else ""
        body = "in" if has_body else "nil"
        lines.append(f"// {name} calls {op}.")
        if op in ("attachments.redirect", "fileOperations.redirect"):
            lines += [f"func(c *Client) {name}(ctx context.Context{arg}) (*http.Response,error) {{",
                      f' return c.stream(ctx,"{op}",{body},"*/*")', "}", ""]
        else:
            lines += [f"func(c *Client) {name}(ctx context.Context{arg}) (*Response[{name}Result],error) {{",
                      f' return invoke[{name}Result](ctx,c,"{op}",{body})', "}", ""]
    (destination / "operations.gen.go").write_text("\n".join(lines))
    subprocess.run(["gofmt", "-w", str(destination / "operations.gen.go")], check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="compare generated output without changing sources")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as tmp:
        files = Path(tmp)
        generate(files)
        for item in sorted(files.glob("*.go")):
            target = ROOT / "raw" / item.name
            if args.check:
                if not target.exists() or item.read_bytes() != target.read_bytes():
                    raise SystemExit(f"stale generated file: {target.name}")
            else:
                target.write_bytes(item.read_bytes())


if __name__ == "__main__":
    main()
