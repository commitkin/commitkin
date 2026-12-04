require "test_helper"

class ApplicationSchemaTest < ActiveSupport::TestCase
  test "every application table has a UUID primary key" do
    pool = ApplicationRecord.connection_pool
    metadata_tables = [ pool.schema_migration.table_name, pool.internal_metadata.table_name ]

    pool.with_connection do |connection|
      (connection.tables - metadata_tables).each do |table|
        primary_key = connection.primary_key(table)
        column = connection.columns(table).find { |candidate| candidate.name == primary_key }
        assert_equal :uuid, column&.type, "#{table} must have a UUID primary key"
      end
    end
  end
end
