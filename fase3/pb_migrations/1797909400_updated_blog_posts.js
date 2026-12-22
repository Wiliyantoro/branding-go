/// <reference path="../pb_data/types.d.ts" />
migrate((app) => {
  const collection = app.findCollectionByNameOrId("pbc_2248329634")

  // update collection data
  unmarshal({
    "createRule": "@request.auth.collectionName = \"agent_api_keys\" && @request.auth.revoked = false",
    "deleteRule": "@request.auth.collectionName = \"agent_api_keys\" && @request.auth.revoked = false",
    "indexes": [
      "CREATE UNIQUE INDEX `idx_blog_posts_slug_unique` ON `blog_posts` (`slug`)"
    ],
    "listRule": "@request.auth.collectionName = \"agent_api_keys\" && @request.auth.revoked = false",
    "updateRule": "@request.auth.collectionName = \"agent_api_keys\" && @request.auth.revoked = false",
    "viewRule": "@request.auth.collectionName = \"agent_api_keys\" && @request.auth.revoked = false"
  }, collection)

  return app.save(collection)
}, (app) => {
  const collection = app.findCollectionByNameOrId("pbc_2248329634")

  // update collection data
  unmarshal({
    "createRule": null,
    "deleteRule": null,
    "indexes": [],
    "listRule": null,
    "updateRule": null,
    "viewRule": null
  }, collection)

  return app.save(collection)
})
