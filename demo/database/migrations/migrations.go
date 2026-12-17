package migrations

import "go.laravel.com/db"

var All = []db.Migration{
	{Name: "0001_01_01_000000_create_users_table", Run: createUsersTable},
	{Name: "0001_01_01_000001_create_cache_table", Run: createCacheTable},
	{Name: "0001_01_01_000002_create_jobs_table", Run: createJobsTable},
	{Name: "0002_create_posts_table", Run: createPostsTable},
	{Name: "0003_add_is_admin_to_users_table", Run: addIsAdminToUsersTable},
	{Name: "0004_add_user_id_to_posts_table", Run: addUserIDToPostsTable},
	{Name: "0005_add_image_to_posts_table", Run: addImageToPostsTable},
	{Name: "0006_create_workflow_tables", Run: createWorkflowTables},
}
