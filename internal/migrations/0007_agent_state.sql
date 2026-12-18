-- The state or province of an agent's public IP (ipinfo's "region"), e.g.
-- "Illinois", shown with the city: "Chicago, Illinois, US".
ALTER TABLE agents ADD COLUMN state TEXT NOT NULL DEFAULT '';
