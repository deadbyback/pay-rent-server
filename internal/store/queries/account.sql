-- name: LockUser :one
SELECT * FROM users WHERE id = @id AND deleted_at IS NULL FOR UPDATE;

-- name: ListOwnedPropertyIDs :many
SELECT property_id FROM property_members
WHERE user_id = @user_id AND role = 'owner' AND removed_at IS NULL;

-- name: DeleteUser :execrows
-- Sessions, sign-in identities and property memberships go with the user.
DELETE FROM users WHERE id = @id;

-- name: PromoteOldestFamilyMember :execrows
-- A property whose owner left goes to its longest-standing family member.
UPDATE property_members m
SET role = 'owner'
FROM (
  SELECT DISTINCT ON (property_id) property_id, user_id
  FROM property_members
  WHERE property_id = ANY(@property_ids::uuid[]) AND role = 'family' AND removed_at IS NULL
  ORDER BY property_id, created_at, user_id
) heir
WHERE m.property_id = heir.property_id AND m.user_id = heir.user_id;

-- name: DeleteOwnerlessProperties :execrows
-- Children (meters, readings, statements, photo records...) go by cascade.
DELETE FROM properties p
WHERE p.id = ANY(@property_ids::uuid[])
  AND NOT EXISTS (
    SELECT 1 FROM property_members m
    WHERE m.property_id = p.id AND m.role = 'owner' AND m.removed_at IS NULL
  );
