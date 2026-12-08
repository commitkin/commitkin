require "fileutils"
require "tempfile"

class Erasure::Journal
  def self.directory
    Rails.env.test? ? Rails.root.join("tmp/erasure-tests", Process.pid.to_s) : Rails.root.join("storage/erasures")
  end

  # Write outside Postgres before acknowledging completion. No credentials or GitHub names go here.
  def self.record!(record)
    contents = record.slice(:id, :owner_key, :installation_key, :account_record_id, :user_record_id, :created_at).to_json
    directories.each do |path|
      Tempfile.create("pending-", path) do |file|
        file.write(contents)
        file.flush
        file.fsync
        File.rename(file.path, path.join("#{record.id}.json"))
      end
      File.open(path, &:fsync)
    end
  end

  def self.replay!
    paths = directories
    if paths.many?
      paths.last.glob("*.json").each do |backup|
        primary = directory.join(backup.basename)
        raise "Restore the current erasure journal" unless primary.file? && FileUtils.compare_file(primary, backup)
      end
    end
    Erasure.where.not(completed_at: nil).find_each do |record|
      raise "Missing erasure journal entry #{record.id}" unless paths.all? { |path| path.join("#{record.id}.json").file? }
    end
    directory.glob("*.json").each do |file|
      data = JSON.parse(file.read).symbolize_keys
      next if Erasure.where.not(completed_at: nil).exists?(id: data.fetch(:id))
      Erasure.transaction do
        record = Erasure.find_or_initialize_by(id: data.fetch(:id))
        record.assign_attributes(data)
        user = User.find_by(id: record.user_record_id) if record.user_record_id
        account = GitHubAccount.find_by(id: record.account_record_id) if record.account_record_id
        # An older backup can predate the local UUID of the last installation or sign-in.
        if account.nil?
          account = GitHubAccount.where(created_at: ..record.created_at).find_each.detect { |row| Erasure.key(:owner, row.github_id) == record.owner_key }
        end
        if user.nil? && record.user_record_id
          user = User.where(created_at: ..record.created_at).find_each.detect { |row| Erasure.key(:owner, row.github_id) == record.owner_key }
        end
        owner_number = account&.github_id || user&.github_id
        installation_number = account&.installation&.github_id
        record.erase_local!(account, user)
        WebhookDelivery.forget_subject!(owner_number, installation_number, personal: record.user_record_id.present?) if owner_number
        record.save!
        record!(record)
        record.update!(completed_at: Time.current, installation_number: nil, grant_token: nil)
      end
    end
  end

  def self.directories
    if Rails.env.production?
      paths = [ directory, Rails.root.join("erasure-backup") ]
      raise "Restore the current erasure journal before starting Commitkin" unless paths.all? { |path| path.join(".initialized").file? }
      paths
    else
      directory.mkpath
      [ directory ]
    end
  end
  private_class_method :directories
end
